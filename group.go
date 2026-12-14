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

// Report maps a query to a read-only result by field name or explicit field address.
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
	inferred         reflect.Type
	nullType         reflect.Type
}

// Count includes every visible row and defaults to the Count field.
func (g Report[T, R]) Count(field ...*int64) Report[T, R] {
	return g.count("COUNT", "", field)
}

// CountDistinct excludes NULL and defaults to CountDistinct followed by the column name.
func (g Report[T, R]) CountDistinct(c column[T], field ...*int64) Report[T, R] {
	return g.count("COUNT DISTINCT", columnName(g.source.model, c), field)
}

// count keeps explicit aliases typed while rejecting multiple destinations.
func (g Report[T, R]) count(fn, col string, fields []*int64) Report[T, R] {
	m := measure{function: fn, column: col}
	switch len(fields) {
	case 0:
		m.inferred = reflect.TypeFor[int64]()
	case 1:
		m.field = fields[0]
	default:
		g.source.err = errors.New("expected at most one count field")
		return g
	}
	return g.appendMeasure(m)
}

// aggregateTarget accepts concrete fields and typed nullable fields without erasing the source type.
type aggregateTarget[V any] interface{ *V | **V | *sql.Null[V] }

// Sum adds non-null values into the matching field, such as SumAmount.
func (g Report[T, R]) Sum[V number](c comparableColumn[T, V]) Report[T, R] {
	return g.inferMeasure[V]("SUM", c)
}

// SumAs totals non-null numeric values in each group.
func (g Report[T, R]) SumAs[V number, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("SUM", c, field)
}

// Avg averages non-null values into a floating point field, such as AvgDuration.
func (g Report[T, R]) Avg[V number](c comparableColumn[T, V]) Report[T, R] {
	return g.inferMeasure[float64]("AVG", c)
}

// AvgAs preserves fractional results even for integer columns.
func (g Report[T, R]) AvgAs[V number, F aggregateTarget[float64]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("AVG", c, field)
}

// Min selects the smallest non-null value into the matching field, such as MinID.
func (g Report[T, R]) Min[V any](c comparableColumn[T, V]) Report[T, R] {
	return g.inferMeasure[V]("MIN", c)
}

// MinAs selects the smallest non-null value in each group.
func (g Report[T, R]) MinAs[V any, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("MIN", c, field)
}

// Max selects the largest non-null value into the matching field, such as MaxID.
func (g Report[T, R]) Max[V any](c comparableColumn[T, V]) Report[T, R] {
	return g.inferMeasure[V]("MAX", c)
}

// MaxAs selects the largest non-null value in each group.
func (g Report[T, R]) MaxAs[V any, F aggregateTarget[V]](c comparableColumn[T, V], field F) Report[T, R] {
	return g.aggregate("MAX", c, field)
}

// inferMeasure retains the value type so the driver cannot silently convert a mismatched field.
func (g Report[T, R]) inferMeasure[V any](fn string, c column[T]) Report[T, R] {
	return g.appendMeasure(measure{
		function: fn, column: columnName(g.source.model, c),
		inferred: reflect.TypeFor[V](), nullType: reflect.TypeFor[sql.Null[V]](),
	})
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
	if m.function == "" || !mappedScalar(m.column, columns) {
		return "", errors.New("invalid measure column")
	}
	var b strings.Builder
	b.Grow(len(m.function) + len(m.column) + 5)
	if m.function == "COUNT DISTINCT" {
		b.WriteString("COUNT(DISTINCT ")
	} else {
		b.WriteString(m.function)
		b.WriteByte('(')
	}
	d.writeScalar(&b, m.column)
	b.WriteByte(')')
	return b.String(), nil
}

// groupPlan keeps output positions aligned with the scan even for interleaved measures.
type groupPlan struct {
	fields            []any
	expressions, keys []string
	indexes           []int
}

// matches resolves a conventional output by name alone, independent of struct and call order.
func (m measure) matches(name string) bool {
	if m.function == "COUNT" {
		return name == "Count"
	}
	prefix := m.function
	if prefix == "COUNT DISTINCT" {
		prefix = "CountDistinct"
	}
	return len(name) > len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) && reportColumn(strings.ReplaceAll(name[len(prefix):], "_", ""), scalarName(m.column))
}

// accepts reserves nullable destinations for aggregates that can produce SQL NULL.
func (m measure) accepts(t reflect.Type) bool {
	return t == m.inferred || m.nullType != nil && (t == m.nullType || t == reflect.PointerTo(m.inferred))
}

// plan resolves the result shape once per execution, before acquiring a cursor.
func (g Report[T, R]) plan(d DB) (groupPlan, error) {
	var p groupPlan
	typ := reflect.TypeFor[R]()
	n := typ.NumField()
	dest := reflect.ValueOf(g.result).Elem()

	if dest.IsValid() {
		p.fields = make([]any, 0, n)
	}
	p.expressions = make([]string, 0, n)
	p.keys = make([]string, 0, max(0, n-len(g.measures)))
	p.indexes = make([]int, 0, n)
	used := make([]bool, len(g.measures))
	for i := range typ.NumField() {
		f := typ.Field(i)
		if !f.IsExported() || f.Tag.Get("db") == "-" {
			continue
		}
		var addr any
		if dest.IsValid() {
			addr = dest.Field(i).Addr().Interface()
			p.fields = append(p.fields, addr)
		}
		var expr string
		for j, m := range g.measures {
			if m.inferred != nil {
				if !m.matches(f.Name) {
					continue
				}
				if !m.accepts(f.Type) {
					return p, fmt.Errorf("invalid %s result %s, expected %s", m.function, f.Name, m.inferred)
				}
			} else if m.field != addr {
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
		p.expressions = append(p.expressions, expr)
		p.indexes = append(p.indexes, i)
	}
	if g.keys != nil && len(g.keys) != len(p.keys) {
		return p, errors.New("group keys must match report fields")
	}
	for i, ok := range used {
		if !ok {
			m := g.measures[i]
			return p, fmt.Errorf("no matching exported result field for %s(%s)", m.function, m.column)
		}
	}
	return p, nil
}

// position binds count filters to COUNT(*) independently of other selected measures.
func (p groupPlan) position(field any) int {
	if field == nil {
		return slices.Index(p.expressions, "COUNT(*)")
	}
	return slices.Index(p.fields, field)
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
		pos := p.position(h.field)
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
		pos := p.position(o.field)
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
		if o.field == nil && i == len(g.order)-1 {
			for _, key := range p.keys {
				b.WriteByte(',')
				b.WriteString(key)
			}
		}
	}
	q.writePage(&b, d)
	return b.String(), args, nil
}
