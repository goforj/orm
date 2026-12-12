package native

import (
	"context"
	"errors"
	"slices"
)

// Load allows paths with different child types on a single parent query.
type Load[P any] interface {
	attach(context.Context, DB, []P) error
	filter(Query[P]) Query[P]
}

// Path keeps child predicates and per-parent limits independent of the root.
type Path[P, C any] struct {
	child            Query[C]
	match            func(Query[P], Query[C]) Query[P]
	parentKind, kind string
	local, remote    string
	through          func(context.Context, DB, string, []any) (string, []any, error)
	link             func(context.Context, DB, []P, Query[C], int) error
	limit            int
}

// Where constrains children without filtering the selected parents.
func (p Path[P, C]) Where(s string, a ...any) Path[P, C] { p.child = p.child.Where(s, a...); return p }

// OrderByDesc controls order within each group.
func (p Path[P, C]) OrderByDesc(col string) Path[P, C] { p.child = p.child.OrderByDesc(col); return p }

// Limit caps each collection separately.
func (p Path[P, C]) Limit(n int) Path[P, C] {
	if n < 0 {
		p.child.err = errors.New("negative path limit")
	}
	p.limit = n
	return p
}

// attach pins the target query to the parent's resolved session.
func (p Path[P, C]) attach(ctx context.Context, d DB, parents []P) error {
	if p.child.err != nil {
		return p.child.err
	}
	p.child.db = d
	return p.link(ctx, d, parents, p.child, p.limit)
}

// Load checks scoped parent IDs before attaching paths to a projected page.
func (q Query[T]) Load(ctx context.Context, rows []T) error {
	if q.err != nil {
		return q.err
	}
	if q.offset != 0 || q.limit >= 0 || q.lock || q.order != "" || len(q.filters) > 0 {
		return errors.New("Load requires a plain root")
	}
	if len(rows) == 0 {
		return nil
	}
	d, err := q.db.pin(ctx, q.model.Name, false)
	if err != nil {
		return err
	}
	if err := q.authorizePage(ctx, d, rows); err != nil {
		return err
	}
	pending := slices.Clone(rows)
	for _, load := range q.loads {
		if err := load.attach(ctx, d, pending); err != nil {
			return err
		}
	}
	copy(rows, pending)
	return nil
}

// Related attaches has-one, has-many and inverse relationships with nullable keys.
func Related[P, C any, K comparable](target *Model[C], column string, local func(*P) *K, remote func(*C) *K, set func(*P, []C), children ...Load[C]) Path[P, C] {
	path := Path[P, C]{remote: column, child: target.Query(DB{}).With(children...), limit: -1}

	path.link = func(ctx context.Context, d DB, parents []P, q Query[C], limit int) error {
		for group := range slices.Chunk(parents, 500) {
			ids := make([]any, 0, len(group))
			for i := range group {
				if id := local(&group[i]); id != nil {
					ids = append(ids, *id)
				}
			}
			var rows []C
			if len(ids) > 0 && limit != 0 {
				q.hint = len(group) * 2
				if limit > 0 {
					q.partition = column
					q.perParent = limit
				}
				var err error
				rows, err = q.Where(column+" IN ?", ids...).All(ctx)
				if err != nil {
					return err
				}
			}
			matches := make(map[K][]C, len(group))
			counts := make(map[K]int, len(group))
			for i := range rows {
				if k := remote(&rows[i]); k != nil {
					counts[*k]++
				}
			}
			storage := make([]C, len(rows))
			for key, n := range counts {
				matches[key] = storage[:0:n]
				storage = storage[n:]
			}
			for i := range rows {
				if k := remote(&rows[i]); k != nil {
					matches[*k] = append(matches[*k], rows[i])
				}
			}
			for i := range group {
				var out []C
				if id := local(&group[i]); id != nil {
					out = matches[*id]
				}
				if limit >= 0 && len(out) > limit {
					out = out[:limit:limit]
				}
				set(&group[i], out)
			}
		}
		return nil
	}
	return path
}

// Through reads association keys once per group before loading shared targets.
func Through[P, J, C any, A, B comparable](join *Model[J], target *Model[C], left, joinRight, right string, parent func(*P) A, source func(*J) A, dest func(*J) B, key func(*C) B, set func(*P, []C), children ...Load[C]) Path[P, C] {
	p := Path[P, C]{remote: right, child: target.Query(DB{}).With(children...), limit: -1}
	p.through = func(ctx context.Context, d DB, owner string, args []any) (string, []any, error) {
		if !slices.Contains(join.Columns, joinRight) {
			return "", nil, errors.New("unknown pivot key")
		}
		col, err := d.quote(joinRight)
		if err != nil {
			return "", nil, err
		}
		return correlated(ctx, d, join.Query(d), col, left, "="+owner, args)
	}
	p.match = func(q Query[P], c Query[C]) Query[P] {
		links := membership(join.Query(q.db), joinRight, c, right)
		return membership(q, q.model.keys()[0], links, left)
	}
	p.link = func(ctx context.Context, d DB, parents []P, q Query[C], limit int) error {
		for group := range slices.Chunk(parents, 500) {
			ids := make([]any, len(group))
			for i := range group {
				ids[i] = parent(&group[i])
			}
			links, err := join.Query(d).Where(left+" IN ?", ids...).All(ctx)
			if err != nil {
				return err
			}
			owners := map[B][]A{}
			for i := range links {
				k := dest(&links[i])
				owners[k] = append(owners[k], source(&links[i]))
			}
			matches := map[A][]C{}
			if len(links) > 0 && limit != 0 {
				// Keep ordering global even when one owner has more targets than the bind budget.
				linked := join.Query(d).Where(left+" IN ?", ids...)
				targetQuery := q
				if limit > 0 {
					targetQuery = q.stableOrder()
				}
				rows, err := membership(targetQuery, right, linked, joinRight).All(ctx)
				if err != nil {
					return err
				}
				for i := range rows {
					for _, id := range owners[key(&rows[i])] {
						if limit < 0 || len(matches[id]) < limit {
							matches[id] = append(matches[id], rows[i])
						}
					}
				}
			}
			for i := range group {
				set(&group[i], matches[parent(&group[i])])
			}
		}
		return nil
	}
	return p
}
