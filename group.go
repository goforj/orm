package orm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Report describes a read-only projection. Its field pointers identify output columns.
type Report[T, R any] struct {
	source       Query[T]
	result       *R
	calculations []Calculation[T]
	keys         []string
	measures     []measure
	having       []comparison
	order        []reportOrder
	paged        bool
}

// measure keeps the source and destination together through report planning.
type measure struct {
	function, column string
	field            any
}

// Count counts every visible row, including rows with null values.
func (g Report[T, R]) Count(field *int64) Report[T, R] {
	return g.appendMeasure(measure{function: "COUNT", field: field})
}

// CountDistinct excludes duplicate and null values.
func (g Report[T, R]) CountDistinct(c column[T], field *int64) Report[T, R] {
	return g.aggregate("COUNT DISTINCT", c, field)
}

// aggregateTarget accepts concrete fields and typed nullable fields without erasing the source type.
type aggregateTarget[V any] interface{ *V | **V | *sql.Null[V] }

// Sum totals non-null numeric values in each group.
func (g Report[T, R]) Sum[V number, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("SUM", c, field)
}

// Avg preserves fractional results even for integer columns.
func (g Report[T, R]) Avg[V number, F aggregateTarget[float64]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("AVG", c, field)
}

// Min selects the smallest non-null value in each group.
func (g Report[T, R]) Min[V any, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("MIN", c, field)
}

// Max selects the largest non-null value in each group.
func (g Report[T, R]) Max[V any, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("MAX", c, field)
}

// aggregate resolves the source binding before the group planner matches the destination by address.
func (g Report[T, R]) aggregate(fn string, c column[T], field any) Report[T, R] {
	return g.appendMeasure(measure{function: fn, column: columnName(g.source.model, c), field: field})
}

// appendMeasure keeps derived reports independent of their parent.
func (g Report[T, R]) appendMeasure(m measure) Report[T, R] {
	g.measures = append(slices.Clip(g.measures), m)
	return g
}

// GroupBy checks that the selected keys match the non-aggregate fields in the report.
func (g Report[T, R]) GroupBy(first column[T], more ...column[T]) Report[T, R] {
	if g.keys != nil {
		g.source.err = errors.New("duplicate group by")
	}
	g.keys = g.source.columnNames(first, more)
	return g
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

// addHaving owns the value so a retained query cannot observe later buffer changes.
func (g Report[T, R]) addHaving(c comparison) Report[T, R] {
	c.value = ownBuffers([]any{c.value})[0]
	g.having = append(slices.Clip(g.having), c)
	return g
}

// reportOrder sorts a grouped result by one of its exported fields.
type reportOrder struct {
	field any
	desc  bool
}

// Limit bounds the number of groups returned after filtering.
func (g Report[T, R]) Limit(n int) Report[T, R] {
	g.source = g.source.Limit(n)
	return g
}

// Offset skips groups after sorting.
func (g Report[T, R]) Offset(n int) Report[T, R] {
	if n < 0 {
		g.source.err = errors.New("negative offset")
	}
	g.source.offset = n
	return g
}

// expression quotes mapped inputs separately from the closed set of aggregate functions.
func (m measure) expression(d DB, columns []string) (string, error) {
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
func (g Report[T, R]) plan(d DB) (groupPlan, error) {
	var p groupPlan
	typ := reflect.TypeFor[R]()
	n := typ.NumField()
	dest := reflect.ValueOf(g.result).Elem()
	if !dest.IsValid() {
		return p, errors.New("grouped measures require a report sample")
	}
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
			if m.field != addr {
				continue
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
			if slices.Contains(p.keys, expr) || g.keys != nil && !slices.Contains(g.keys, column) {
				return p, errors.New("group keys must match report fields")
			}
			p.keys = append(p.keys, expr)
		}
		p.fields = append(p.fields, addr)
		p.expressions = append(p.expressions, expr)
		p.indexes = append(p.indexes, i)
	}
	if g.keys != nil && len(g.keys) != len(p.keys) {
		return p, errors.New("group keys must match report fields")
	}
	if slices.Contains(used, false) {
		return p, errors.New("measure must name an exported result field")
	}
	return p, nil
}

// statement repeats aggregate expressions in HAVING because PostgreSQL cannot use a select alias there.
func (g Report[T, R]) statement(ctx context.Context, d DB, p groupPlan) (string, []any, error) {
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
