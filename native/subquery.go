package native

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// WhereHas restricts the parent set without duplicating a parent for each matching child.
func (b Bound[T, K, Q]) WhereHas(path Load[T]) Q { return b.next(path.filter(b.Query)) }

// filter compiles related membership on the same routed database as the root.
func (p Path[P, C]) filter(q Query[P]) Query[P] {
	if p.limit >= 0 || p.child.order != "" || len(p.child.loads) != 0 {
		q.err = errors.New("membership filter cannot discard a child window or eager load")
		return q
	}
	if p.parentKind != "" {
		q = q.Where(p.parentKind+" = ?", p.kind)
	}
	return p.match(q, p.child)
}

// OnOwner marks the source column and discriminator of an inverse path.
func (p Path[P, C]) OnOwner(column, kindColumn, kind string) Path[P, C] {
	p.parentKind = kindColumn
	p.kind = kind
	match := p.match
	p.match = func(q Query[P], child Query[C]) Query[P] {
		q = match(q, child)
		if q.err == nil {
			q.filters[len(q.filters)-1].column = column
		}
		return q
	}
	return p
}

// WhereSubquery matches a column against a separately scoped single-column subquery.
func WhereSubquery[P, C any](parent querySource[P], local string, child querySource[C], column string) Query[P] {
	q, c := parent.queryHandle(), child.queryHandle()
	if c.db != q.db {
		q.err = errors.New("different subquery session")
		return q
	}
	return membership(q, local, c, column)
}

// membership threads the outer placeholder offset through all inner predicates.
func membership[P, C any](q Query[P], local string, c Query[C], column string) Query[P] {
	if c.err != nil {
		q.err = c.err
		return q
	}
	if !slices.Contains(q.model.Columns, local) || !slices.Contains(c.model.Columns, column) || c.limit >= 0 || c.offset != 0 || c.lock || len(c.loads) > 0 || c.order != "" {
		q.err = errors.New("invalid membership subquery")
		return q
	}
	return q.add(predicate{column: local, op: "IN ?", selectKeys: func(ctx context.Context, d DB, b *strings.Builder, args []any) ([]any, error) {
		inner, err := c.secure(ctx, d, false)
		if err != nil {
			return nil, err
		}
		table, err := d.table(inner.model.Name)
		if err != nil {
			return nil, err
		}
		col, err := d.quote(column)
		if err != nil {
			return nil, err
		}
		b.WriteString("SELECT " + col + " FROM " + table)
		return inner.filtersSQL(ctx, b, args)
	}})
}

// Joined contains the two complete model projections for a matching pair.
type Joined[L, R any] struct {
	Left  L
	Right R
}

// Join returns all pairs from two filtered models, applying policy within each derived table.
func Join[L, R any](ctx context.Context, left querySource[L], local string, right querySource[R], foreign string) ([]Joined[L, R], error) {
	l, r := left.queryHandle(), right.queryHandle()
	if l.err != nil {
		return nil, l.err
	}
	if r.err != nil {
		return nil, r.err
	}
	if l.db != r.db || !slices.Contains(l.model.Columns, local) || !slices.Contains(r.model.Columns, foreign) {
		return nil, errors.New("invalid join")
	}
	var out []Joined[L, R]
	err := l.db.run(ctx, l.model.Name, "join", false, false, func(ctx context.Context, d DB, e *Event) error {
		var b strings.Builder
		b.WriteString("SELECT a.*,b.* FROM (")
		args, err := derived(ctx, d, &b, l, nil)
		if err != nil {
			return err
		}
		b.WriteString(") AS a JOIN (")
		args, err = derived(ctx, d, &b, r, args)
		if err != nil {
			return err
		}
		a, err := d.quote(local)
		if err != nil {
			return err
		}
		c, err := d.quote(foreign)
		if err != nil {
			return err
		}
		b.WriteString(") AS b ON a." + a + "=b." + c)
		rows, err := d.conn().QueryContext(ctx, b.String(), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := len(l.model.Columns)
		dest := make([]any, n+len(r.model.Columns))
		for rows.Next() {
			var v Joined[L, R]
			l.model.Bind(&v.Left, dest[:n])
			r.model.Bind(&v.Right, dest[n:])
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			out = append(out, v)
			e.Rows++
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// derived rejects windows that would otherwise move across the join boundary.
func derived[T any](ctx context.Context, d DB, b *strings.Builder, q Query[T], args []any) ([]any, error) {
	if q.limit >= 0 || q.offset != 0 || q.lock || q.order != "" || len(q.loads) > 0 {
		return nil, errors.New("join needs filtered sources without windows")
	}
	q, err := q.secure(ctx, d, false)
	if err != nil {
		return nil, err
	}
	table, err := d.table(q.model.Name)
	if err != nil {
		return nil, err
	}
	columns, err := d.columns(q.model.Columns)
	if err != nil {
		return nil, err
	}
	b.WriteString("SELECT " + columns + " FROM " + table)
	return q.filtersSQL(ctx, b, args)
}
