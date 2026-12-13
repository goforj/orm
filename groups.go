package orm

import (
	"context"
	"slices"
)

// Group holds a count and its grouping fields. Other fields of Key have their zero values.
type Group[T any] struct {
	Key   T
	Count int64
}

// Groups counts visible rows by one or more model columns.
type Groups[T any] struct {
	report     Grouped[Group[T], T]
	keys       []string
	descending bool
}

// GroupBy groups matching rows before applying group filters and pagination.
func (q Query[T]) GroupBy(first column[T], more ...column[T]) Groups[T] {
	return Groups[T]{report: Grouped[Group[T], T]{source: q.groupSource()}, keys: q.columnNames(first, more)}
}

// GroupBy counts duplicate entries even when the model has no identity.
func (a AppendQuery[T]) GroupBy(first column[T], more ...column[T]) Groups[T] {
	return a.q.GroupBy(first, more...)
}

// HavingAtLeast excludes groups with fewer than n matching rows.
func (g Groups[T]) HavingAtLeast(n int64) Groups[T] {
	g.report = g.report.Having(comparison{field: 0, op: ">=", value: n})
	return g
}

// OrderByCountDesc ranks the largest groups first, breaking ties by the grouping columns.
func (g Groups[T]) OrderByCountDesc() Groups[T] {
	g.descending = true
	return g
}

// Limit bounds the number of groups returned after counting.
func (g Groups[T]) Limit(n int) Groups[T] {
	g.report = g.report.Limit(n)
	return g
}

// Offset skips groups in the same order used by Count.
func (g Groups[T]) Offset(n int) Groups[T] {
	g.report = g.report.Offset(n)
	return g
}

// Count returns one row per distinct key, ordered by the grouping columns unless ranked by count.
func (g Groups[T]) Count(ctx context.Context) ([]Group[T], error) {
	q := g.report.source
	if q.err != nil {
		return nil, q.err
	}
	if q.model == nil || q.model.Bind == nil {
		return nil, errColumn
	}
	g.report.order = make([]reportOrder, 0, len(g.keys)+1)
	if g.descending {
		g.report.order = append(g.report.order, reportOrder{field: 0, desc: true})
	}
	for i := range g.keys {
		g.report.order = append(g.report.order, reportOrder{field: i + 1})
	}
	fields := make([]any, len(q.model.Columns))
	return g.report.read(ctx, g.plan, func(row *Group[T], indexes []int, dest []any) {
		q.model.Bind(&row.Key, fields)
		dest[0] = &row.Count
		for i, pos := range indexes {
			dest[i+1] = fields[pos]
		}
	})
}

// plan reserves position zero for the count and binds each key in declaration order.
func (g Groups[T]) plan(d DB) (groupPlan, error) {
	n := len(g.keys)
	p := groupPlan{fields: make([]any, n+1), expressions: make([]string, n+1), indexes: make([]int, n)}
	p.fields[0], p.expressions[0] = 0, "COUNT(*)"
	for i, name := range g.keys {
		pos := slices.Index(g.report.source.model.Columns, name)
		if pos < 0 || slices.Contains(g.keys[:i], name) {
			return p, errColumn
		}
		col, err := d.quote(name)
		if err != nil {
			return p, err
		}
		p.indexes[i], p.fields[i+1], p.expressions[i+1] = pos, i+1, col
	}
	p.keys = p.expressions[1:]
	return p, nil
}
