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

// measure keeps the source and destination together through report planning.
type measure[T any] struct {
	function, column string
	model            *Model[T]
	field            any
}

// As assigns an aggregate to a different report field of the same type.
func (c Column[T, V]) As(field *V) measure[T] {
	return measure[T]{model: c.model, column: c.name, field: field}
}

// As binds a result whose type differs from the input, such as a nullable maximum or a fractional average.
func As[T, V, R any](source valueColumn[T, V], field *R) measure[T] {
	if missingInput(source) {
		return measure[T]{}
	}
	c := source.scalar()
	return measure[T]{model: c.model, column: c.name, field: field}
}

type resultColumn[T any] interface{ result() measure[T] }

// result lets an unaliased aggregate reuse the report's column mapping.
func (c Column[T, V]) result() measure[T] { return measure[T]{model: c.model, column: c.name} }

// result keeps explicit report aliases separate from model columns.
func (m measure[T]) result() measure[T] { return m }

// Count counts every visible row, including rows with null values.
func (g Grouped[R, T]) Count(field *int64) Grouped[R, T] {
	return g.appendMeasure(measure[T]{function: "COUNT", field: field})
}

// CountDistinct excludes duplicate and null values.
func (g Grouped[R, T]) CountDistinct(c column[T], field *int64) Grouped[R, T] {
	return g.appendMeasure(measure[T]{function: "COUNT DISTINCT", model: g.source.model, column: columnName(g.source.model, c), field: field})
}

// Sum totals non-null values in each group.
func (g Grouped[R, T]) Sum(c resultColumn[T]) Grouped[R, T] { return g.aggregate("SUM", c) }

// Avg averages non-null values in each group.
func (g Grouped[R, T]) Avg(c resultColumn[T]) Grouped[R, T] { return g.aggregate("AVG", c) }

// Min selects the smallest non-null value in each group.
func (g Grouped[R, T]) Min(c resultColumn[T]) Grouped[R, T] { return g.aggregate("MIN", c) }

// Max selects the largest non-null value in each group.
func (g Grouped[R, T]) Max(c resultColumn[T]) Grouped[R, T] { return g.aggregate("MAX", c) }

// aggregate preserves earlier queries when a report is reused with different measures.
func (g Grouped[R, T]) aggregate(fn string, c resultColumn[T]) Grouped[R, T] {
	if missingInput(c) {
		g.source.err = errColumn
		return g
	}
	m := c.result()
	m.function = fn
	return g.appendMeasure(m)
}

// appendMeasure keeps derived reports independent of their parent.
func (g Grouped[R, T]) appendMeasure(m measure[T]) Grouped[R, T] {
	g.measures = append(slices.Clip(g.measures), m)
	return g
}

// Grouped keeps aggregate filters and paging separate from model queries and writes.
type Grouped[R, T any] struct {
	source   Query[T]
	result   *R
	measures []measure[T]
	having   []comparison
	order    []reportOrder
}

// GroupBy groups visible rows by the exported report fields left over after assigning measures.
// Use field addresses from the same report variable for aggregates, filters and ordering.
// The report supplies field identities only. All scans go into new rows.
func GroupBy[R, T any](source querySource[T], result *R) Grouped[R, T] {
	q := source.queryHandle().groupSource()
	if q.err == nil && result == nil {
		q.err = errors.New("expected a report destination")
	}
	return Grouped[R, T]{source: q, result: result}
}

// groupSource prevents row-level paging or locks from silently changing group semantics.
func (q Query[T]) groupSource() Query[T] {
	if q.err == nil && (q.model == nil || q.order != "" || q.limit >= 0 || q.offset != 0 || q.lock || len(q.loads) != 0) {
		q.err = errors.New("expected a report, measures and an unordered source without loads, locks or paging")
	}
	return q
}

// comparison binds a condition to an aggregate field.
type comparison struct {
	field any
	op    string
	value any
}

// Eq selects groups whose measure is equal to the supplied value.
func Eq[V any](field *V, value V) comparison { return comparison{field, "=", value} }

// Ne selects groups whose measure is different from the supplied value.
func Ne[V any](field *V, value V) comparison { return comparison{field, "<>", value} }

// Gte selects groups whose measure is at least the supplied value.
func Gte[V any](field *V, value V) comparison { return comparison{field, ">=", value} }

// Lte selects groups whose measure is at most the supplied value.
func Lte[V any](field *V, value V) comparison { return comparison{field, "<=", value} }

// Lt selects groups whose measure is less than the supplied value.
func Lt[V any](field *V, value V) comparison { return comparison{field, "<", value} }

// Gt selects groups whose measure is greater than the supplied value.
func Gt[V any](field *V, value V) comparison { return comparison{field, ">", value} }

// Having requires every supplied comparison to match the group.
func (g Grouped[R, T]) Having(c comparison) Grouped[R, T] {
	c.value = ownBuffers([]any{c.value})[0]
	g.having = append(slices.Clip(g.having), c)
	return g
}

// reportOrder sorts a grouped result by one of its exported fields.
type reportOrder struct {
	field any
	desc  bool
}

// Asc sorts report values from lowest to highest.
func Asc[V any](field *V) reportOrder { return reportOrder{field, false} }

// Desc sorts report values from highest to lowest.
func Desc[V any](field *V) reportOrder { return reportOrder{field, true} }

// Sort uses subsequent fields to break ties between groups.
func (g Grouped[R, T]) Sort(first reportOrder, more ...reportOrder) Grouped[R, T] {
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
func (m measure[T]) expression(d DB, columns []string) (string, error) {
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
	used := make([]bool, len(g.measures))
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() || f.Tag.Get("db") == "-" {
			continue
		}
		addr := dest.Field(i).Addr().Interface()
		var expr string
		for j, m := range g.measures {
			if m.field == nil {
				column, err := mappedReportColumn(f.Name, g.source.model.Columns)
				if err != nil {
					return p, err
				}
				if column == "" || column != m.column {
					continue
				}
			} else if m.field != addr {
				continue
			}
			if m.function != "COUNT" && m.model != g.source.model {
				return p, errColumn
			}
			if expr != "" || used[j] {
				return p, fmt.Errorf("duplicate measure %q", f.Name)
			}
			var err error
			expr, err = m.expression(d, g.source.model.Columns)
			if err != nil {
				return p, err
			}
			used[j] = true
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
	if slices.Contains(used, false) {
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
	if q.model == nil || len(g.measures) == 0 {
		return nil, errors.New("expected a group source and at least one measure")
	}
	return g.read(ctx, g.plan, func(row *R, indexes []int, dest []any) {
		v := reflect.ValueOf(row).Elem()
		for i, field := range indexes {
			dest[i] = v.Field(field).Addr().Interface()
		}
	})
}

// read shares policy, routing, argument binding and cursor handling across result shapes.
func (g Grouped[R, T]) read(ctx context.Context, plan func(DB) (groupPlan, error), bind func(*R, []int, []any)) ([]R, error) {
	q := g.source
	var out []R
	err := q.db.run(ctx, q.model.Name, "aggregate", false, false, func(ctx context.Context, d DB, e *Event) error {
		p, err := plan(d)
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
		dest := make([]any, len(p.expressions))
		for rows.Next() {
			var zero R
			out = append(out, zero)
			bind(&out[len(out)-1], p.indexes, dest)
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
