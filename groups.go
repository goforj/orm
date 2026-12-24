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
	report     Report[T, T]
	keys       []string
	descending bool
}

// GroupBy groups matching rows before applying group filters and pagination.
func (q Query[T]) GroupBy(first column[T], more ...column[T]) Groups[T] {
	return Groups[T]{report: Report[T, T]{source: groupSource(q)}, keys: columnNames(q, first, more)}
}

// GroupBy counts duplicate entries even when the model has no identity.
func (a AppendQuery[T]) GroupBy(first column[T], more ...column[T]) Groups[T] {
	return a.q.GroupBy(first, more...)
}

// HavingAtLeast excludes groups with fewer than n matching rows.
func (g Groups[T]) HavingAtLeast(n int64) Groups[T] {
	g.report = g.report.addHaving(comparison{field: 0, op: ">=", value: n})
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
	if err := g.validate(); err != nil {
		return nil, err
	}
	q := g.report.source
	fields := make([]any, len(q.model.Columns))
	return readGroups(ctx, g.ordered(), g.plan, func(row *Group[T], p groupPlan, dest []any) {
		q.model.Bind(&row.Key, fields)
		dest[0] = &row.Count
		for i, pos := range p.indexes {
			dest[i+1] = fields[pos]
		}
	})
}

// validate ensures a grouped count can populate its model key before routing the query.
func (g Groups[T]) validate() error {
	q := g.report.source
	if q.err != nil {
		return q.err
	}
	if q.model == nil || q.model.Bind == nil {
		return errColumn
	}
	return nil
}

// ordered uses the same tie breakers for Count and Inspect.
func (g Groups[T]) ordered() Report[T, T] {
	g.report.order = make([]reportOrder, 0, len(g.keys)+1)
	if g.descending {
		g.report.order = append(g.report.order, reportOrder{field: 0, desc: true})
	}
	for i := range g.keys {
		g.report.order = append(g.report.order, reportOrder{field: i + 1})
	}
	return g.report
}

// Inspect returns the parameterized group count and argument count without fetching rows.
func (g Groups[T]) Inspect(ctx context.Context) (string, int, error) {
	if err := g.validate(); err != nil {
		return "", 0, err
	}
	return g.ordered().inspectGroups(ctx, g.plan)
}

// inspectGroups shares the grouping plan, policy and SQL compiler with readGroups.
func (g Report[T, R]) inspectGroups(ctx context.Context, plan func(DB) (groupPlan, error)) (string, int, error) {
	q := g.source
	if q.err != nil {
		return "", 0, q.err
	}
	if q.model == nil {
		return "", 0, errColumn
	}
	d, err := q.db.pin(ctx, q.model.Name, false)
	if err != nil {
		return "", 0, err
	}
	p, err := plan(d)
	if err != nil {
		return "", 0, err
	}
	text, args, err := g.statement(ctx, d, p)
	return text, len(args), err
}

// readGroups shares cursor and callback handling across model counts and custom reports.
func readGroups[T, S, R any](ctx context.Context, g Report[T, S], plan func(DB) (groupPlan, error), bind func(*R, groupPlan, []any)) ([]R, error) {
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
		rows, err := d.querySQL(ctx, d.conn(), text, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = make([]R, 0, max(q.hint, min(256, q.limit)))
		dest := make([]any, len(p.expressions))
		var binary binaryColumns
		for rows.Next() {
			var zero R
			out = append(out, zero)
			bind(&out[len(out)-1], p, dest)
			binary.bind(dest)
			if err := rows.Scan(dest...); err != nil {
				return err
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		e.Rows = int64(len(out))
		return afterFind(ctx, d, e, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// plan reserves position zero for the count and binds each key in declaration order.
func (g Groups[T]) plan(d DB) (groupPlan, error) {
	n := len(g.keys)
	p := groupPlan{fields: make([]any, n+1), expressions: make([]string, n+1), indexes: make([]int, n)}
	p.fields[0], p.expressions[0] = 0, "COUNT(*)"
	for i, name := range g.keys {
		if g.report.source.model.transformed(name) {
			return groupPlan{}, errStoredExpression
		}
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
