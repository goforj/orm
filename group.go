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

// Measure binds an aggregate to a field on the report passed to GroupBy.
type Measure struct {
	function, column string
	model, field     any
}

// Count includes every visible row, including rows with null values.
func Count(field *int64) Measure { return Measure{function: "COUNT", field: field} }

// CountDistinct counts distinct non-null values in a mapped column.
func CountDistinct[T, V any](c Column[T, V], field *int64) Measure {
	return Measure{"COUNT DISTINCT", c.name, c.model, field}
}

// Sum totals non-null values, allowing a wider or nullable result.
func Sum[T, V, R any](c Column[T, V], field *R) Measure {
	return Measure{"SUM", c.name, c.model, field}
}

// Avg averages non-null values, allowing a fractional or nullable result.
func Avg[T, V, R any](c Column[T, V], field *R) Measure {
	return Measure{"AVG", c.name, c.model, field}
}

// Min selects the smallest non-null value in a group.
func Min[T, V, R any](c Column[T, V], field *R) Measure {
	return Measure{"MIN", c.name, c.model, field}
}

// Max selects the largest non-null value in a group.
func Max[T, V, R any](c Column[T, V], field *R) Measure {
	return Measure{"MAX", c.name, c.model, field}
}

// Grouped keeps aggregate filters and paging separate from model queries and writes.
type Grouped[R, T any] struct {
	source   Query[T]
	result   *R
	measures []Measure
	having   []Comparison
	order    []ReportOrder
}

// GroupBy groups visible rows by the exported report fields left over after assigning measures.
// Use field addresses from the same report variable for aggregates, filters and ordering.
// The report supplies field identities only. All scans go into new rows.
func GroupBy[R, T any](source querySource[T], result *R, measures ...Measure) Grouped[R, T] {
	q := source.queryHandle()
	if q.err == nil && (result == nil || len(measures) == 0 || q.model == nil || q.order != "" || q.limit >= 0 || q.offset != 0 || q.lock || len(q.loads) != 0) {
		q.err = errors.New("expected a report, measures and an unordered source without loads, locks or paging")
	}
	return Grouped[R, T]{source: q, result: result, measures: slices.Clone(measures)}
}

// Comparison binds a condition to an aggregate field.
type Comparison struct {
	field any
	op    string
	value any
}

// Equal selects groups whose measure is equal to the supplied value.
func Equal[V any](field *V, value V) Comparison { return Comparison{field, "=", value} }

// NotEqual selects groups whose measure is different from the supplied value.
func NotEqual[V any](field *V, value V) Comparison { return Comparison{field, "<>", value} }

// AtLeast selects groups whose measure is at least the supplied value.
func AtLeast[V any](field *V, value V) Comparison { return Comparison{field, ">=", value} }

// AtMost selects groups whose measure is at most the supplied value.
func AtMost[V any](field *V, value V) Comparison { return Comparison{field, "<=", value} }

// LessThan selects groups whose measure is less than the supplied value.
func LessThan[V any](field *V, value V) Comparison { return Comparison{field, "<", value} }

// GreaterThan selects groups whose measure is greater than the supplied value.
func GreaterThan[V any](field *V, value V) Comparison { return Comparison{field, ">", value} }

// Having requires every supplied comparison to match the group.
func (g Grouped[R, T]) Having(c Comparison) Grouped[R, T] {
	c.value = ownBuffers([]any{c.value})[0]
	g.having = append(slices.Clip(g.having), c)
	return g
}

// ReportOrder sorts a grouped result by one of its exported fields.
type ReportOrder struct {
	field any
	desc  bool
}

// Asc sorts report values from lowest to highest.
func Asc[V any](field *V) ReportOrder { return ReportOrder{field, false} }

// Desc sorts report values from highest to lowest.
func Desc[V any](field *V) ReportOrder { return ReportOrder{field, true} }

// OrderBy uses subsequent fields to break ties between groups.
func (g Grouped[R, T]) OrderBy(first ReportOrder, more ...ReportOrder) Grouped[R, T] {
	g.order = append(append(slices.Clip(g.order), first), more...)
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
		return "", errors.New("invalid measure column")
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
	fields            []any
	expressions, keys []string
	indexes           []int
}

// plan resolves the result shape once per execution, before acquiring a cursor.
func (g Grouped[R, T]) plan(d DB) (groupPlan, error) {
	var p groupPlan
	typ := reflect.TypeFor[R]()
	if typ.Kind() != reflect.Struct {
		return p, errors.New("expected a grouped report struct")
	}
	n := typ.NumField()
	dest := reflect.ValueOf(g.result).Elem()
	p.fields = make([]any, 0, n)
	p.expressions = make([]string, 0, n)
	p.keys = make([]string, 0, max(0, n-len(g.measures)))
	p.indexes = make([]int, 0, n)
	used := 0
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() || f.Tag.Get("db") == "-" {
			continue
		}
		addr := dest.Field(i).Addr().Interface()
		var expr string
		for _, m := range g.measures {
			if m.field != addr {
				continue
			}
			if m.function != "COUNT" && m.model != g.source.model {
				return p, errColumn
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
		p.fields = append(p.fields, addr)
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
		pos := slices.Index(p.fields, h.field)
		if pos < 0 || slices.Contains(p.keys, p.expressions[pos]) {
			return "", nil, errors.New("expected a measure from this report")
		}
		if i == 0 {
			b.WriteString(" HAVING ")
		} else {
			b.WriteString(" AND ")
		}
		b.WriteString(p.expressions[pos] + " " + h.op + " ")
		args = append(args, h.value)
		d.writeParam(&b, len(args))
	}
	for i, o := range g.order {
		pos := slices.Index(p.fields, o.field)
		if pos < 0 {
			return "", nil, errors.New("expected an ordering field from this report")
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
