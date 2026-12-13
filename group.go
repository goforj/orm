package orm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Measure maps one aggregate to an exported field of a grouped report.
type Measure struct {
	function, column, field string
}

// Count includes every visible row in the group, including rows with null values.
func Count(field string) Measure { return Measure{"COUNT", "*", field} }

// CountDistinct counts different non-null values of a mapped column.
func CountDistinct(column, field string) Measure { return Measure{"COUNT DISTINCT", column, field} }

// Sum totals the non-null values of a mapped column.
func Sum(column, field string) Measure { return Measure{"SUM", column, field} }

// Avg averages the non-null values of a mapped column.
func Avg(column, field string) Measure { return Measure{"AVG", column, field} }

// Min selects the smallest non-null value of a mapped column.
func Min(column, field string) Measure { return Measure{"MIN", column, field} }

// Max selects the largest non-null value of a mapped column.
func Max(column, field string) Measure { return Measure{"MAX", column, field} }

// Grouped keeps aggregate filters and paging separate from model queries and writes.
type Grouped[R, T any] struct {
	source   Query[T]
	measures []Measure
	having   []predicate
	order    []groupOrder
}

type groupOrder struct {
	field string
	desc  bool
}

// GroupBy groups visible rows by the exported fields of R that are not measures.
// Names match mapped columns ignoring case and underscores. A db:"-" field is skipped.
// Use nullable destinations for aggregates other than counts when all inputs may be null.
// Apply filters before GroupBy and order or page the groups afterward.
func GroupBy[R, T any](source readSource[T], measures ...Measure) Grouped[R, T] {
	q := source.readQuery()
	if q.err == nil && (len(measures) == 0 || q.model == nil || q.order != "" || q.limit >= 0 || q.offset != 0 || q.lock || len(q.loads) != 0) {
		q.err = errors.New("expected measures and a filtered, unordered source without loads, locks or paging")
	}
	return Grouped[R, T]{source: q, measures: slices.Clone(measures)}
}

// Having compares a measure by Go field name, for example Having("Total >= ?", 2).
// Repeated calls require every comparison to match.
func (g Grouped[R, T]) Having(expr string, value any) Grouped[R, T] {
	field, op, _ := strings.Cut(expr, " ")
	switch op {
	case "= ?", "<> ?", "< ?", "> ?", "<= ?", ">= ?":
		g.having = append(slices.Clip(g.having), predicate{column: field, op: op, args: cloneArgs([]any{value})})
	default:
		g.source.err = fmt.Errorf("unsupported aggregate comparison %q", expr)
	}
	return g
}

// OrderBy sorts groups by an exported result field.
func (g Grouped[R, T]) OrderBy(field string) Grouped[R, T] {
	g.order = append(slices.Clip(g.order), groupOrder{field, false})
	return g
}

// OrderByDesc sorts groups by an exported result field in descending order.
func (g Grouped[R, T]) OrderByDesc(field string) Grouped[R, T] {
	g.order = append(slices.Clip(g.order), groupOrder{field, true})
	return g
}

// Limit bounds the number of groups returned after filtering.
func (g Grouped[R, T]) Limit(n int) Grouped[R, T] {
	g.source = g.source.Limit(n)
	return g
}

// Offset skips groups after sorting.
func (g Grouped[R, T]) Offset(n int) Grouped[R, T] {
	if n < 0 {
		g.source.err = errors.New("negative offset")
	}
	g.source.offset = n
	return g
}

// expression quotes mapped inputs separately from the closed set of aggregate functions.
func (m Measure) expression(d DB, columns []string) (string, error) {
	if m.function == "COUNT" {
		return "COUNT(*)", nil
	}
	if m.function == "" || !slices.Contains(columns, m.column) {
		return "", fmt.Errorf("invalid measure for %q", m.field)
	}
	col, err := d.quote(m.column)
	if err != nil {
		return "", err
	}
	if m.function == "COUNT DISTINCT" {
		return "COUNT(DISTINCT " + col + ")", nil
	}
	return m.function + "(" + col + ")", nil
}

// groupPlan keeps output positions aligned with the scan even for interleaved measures.
type groupPlan struct {
	fields, expressions, keys []string
	indexes                   []int
}

// plan resolves the result shape once per execution, before acquiring a cursor.
func (g Grouped[R, T]) plan(d DB) (groupPlan, error) {
	var p groupPlan
	typ := reflect.TypeFor[R]()
	if typ.Kind() != reflect.Struct {
		return p, errors.New("expected a grouped report struct")
	}
	n := typ.NumField()
	p.fields = make([]string, 0, n)
	p.expressions = make([]string, 0, n)
	p.keys = make([]string, 0, max(0, n-len(g.measures)))
	p.indexes = make([]int, 0, n)
	used := 0
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() || f.Tag.Get("db") == "-" {
			continue
		}
		var expr string
		for _, m := range g.measures {
			if m.field != f.Name {
				continue
			}
			if expr != "" {
				return p, fmt.Errorf("duplicate measure %q", f.Name)
			}
			var err error
			expr, err = m.expression(d, g.source.model.Columns)
			if err != nil {
				return p, err
			}
			used++
		}
		if expr == "" {
			column, err := mappedReportColumn(f.Name, g.source.model.Columns)
			if err != nil {
				return p, err
			}
			if column == "" {
				return p, fmt.Errorf("unknown group field %q", f.Name)
			}
			expr, err = d.quote(column)
			if err != nil {
				return p, err
			}
			p.keys = append(p.keys, expr)
		}
		p.fields = append(p.fields, f.Name)
		p.expressions = append(p.expressions, expr)
		p.indexes = append(p.indexes, i)
	}
	if used != len(g.measures) {
		return p, errors.New("measure must name an exported result field")
	}
	return p, nil
}

// statement repeats aggregate expressions in HAVING because PostgreSQL cannot use a select alias there.
func (g Grouped[R, T]) statement(ctx context.Context, d DB, p groupPlan) (string, []any, error) {
	q, err := g.source.secure(ctx, d, false)
	if err != nil {
		return "", nil, err
	}
	table, err := d.table(q.model.Name)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(p.expressions, ",") + " FROM " + table)
	args, err := q.filtersSQL(ctx, &b, nil)
	if err != nil {
		return "", nil, err
	}
	if len(p.keys) > 0 {
		b.WriteString(" GROUP BY " + strings.Join(p.keys, ","))
	}
	if len(args)+len(g.having) > d.budget() {
		return "", nil, errors.New("query exceeds dialect parameter budget")
	}
	for i, h := range g.having {
		pos := slices.Index(p.fields, h.column)
		if pos < 0 || slices.Contains(p.keys, p.expressions[pos]) {
			return "", nil, fmt.Errorf("unknown measure %q", h.column)
		}
		if i == 0 {
			b.WriteString(" HAVING ")
		} else {
			b.WriteString(" AND ")
		}
		b.WriteString(p.expressions[pos] + " " + strings.TrimSuffix(h.op, "?"))
		args = append(args, h.args[0])
		d.writeParam(&b, len(args))
	}
	for i, o := range g.order {
		pos := slices.Index(p.fields, o.field)
		if pos < 0 {
			return "", nil, fmt.Errorf("unknown group order field %q", o.field)
		}
		if i == 0 {
			b.WriteString(" ORDER BY ")
		} else {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(pos + 1))
		if o.desc {
			b.WriteString(" DESC")
		}
	}
	q.writePage(&b, d)
	return b.String(), args, nil
}

// All returns the complete report in one statement without hydrating source models.
func (g Grouped[R, T]) All(ctx context.Context) ([]R, error) {
	q := g.source
	if q.err != nil {
		return nil, q.err
	}
	if q.model == nil {
		return nil, errors.New("missing group source")
	}
	var out []R
	err := q.db.run(ctx, q.model.Name, "aggregate", false, false, func(ctx context.Context, d DB, e *Event) error {
		p, err := g.plan(d)
		if err != nil {
			return err
		}
		text, args, err := g.statement(ctx, d, p)
		if err != nil {
			return err
		}
		rows, err := d.conn().QueryContext(ctx, text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]R, 0, min(256, max(0, q.limit)))
		dest := make([]any, len(p.indexes))
		for rows.Next() {
			var zero R
			out = append(out, zero)
			v := reflect.ValueOf(&out[len(out)-1]).Elem()
			for i, field := range p.indexes {
				dest[i] = v.Field(field).Addr().Interface()
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
		}
		e.Rows = int64(len(out))
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
