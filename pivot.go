package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
)

// Pivot changes membership for one visible parent without changing either endpoint.
type Pivot[K comparable] struct {
	edit func(context.Context, []K, bool, bool) error
}

// apply rejects a zero pivot before dispatching any membership changes.
func (p Pivot[K]) apply(ctx context.Context, ids []K, add, replace bool) error {
	if p.edit == nil {
		return errors.New("uninitialized pivot")
	}
	return p.edit(ctx, ids, add, replace)
}

// Attach adds each missing visible target once.
func (p Pivot[K]) Attach(ctx context.Context, ids ...K) error { return p.apply(ctx, ids, true, false) }

// Detach removes only the named targets. An empty list is a no-op.
func (p Pivot[K]) Detach(ctx context.Context, ids ...K) error { return p.apply(ctx, ids, false, false) }

// Replace reconciles visible memberships while leaving hidden targets untouched.
func (p Pivot[K]) Replace(ctx context.Context, ids ...K) error { return p.apply(ctx, ids, true, true) }

// Clear removes all visible targets from this owner.
func (p Pivot[K]) Clear(ctx context.Context) error { return p.Replace(ctx) }

// Membership verifies both ends inside a transaction before writing any links.
func Membership[P, J, C any, A, B comparable](db DB, parent *Model[P], join *Model[J], child *Model[C], owner A, left, right string, source func(*J) B, makeLink func(A, B) J) Pivot[B] {
	return Pivot[B]{edit: func(ctx context.Context, ids []B, add, replace bool) error {
		if len(ids) == 0 && !replace {
			return nil
		}
		var zero A
		if owner == zero {
			return errors.New("unset owner key")
		}
		var opts *sql.TxOptions
		if db.tx == nil && db.cfg.Dialect == MySQL && db.cfg.Hooks.Before != nil {
			// A before hook can read before the owner lock. Keep later reads current
			// without locking an empty index range shared by unrelated owners.
			opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
		}
		return db.writeTransaction(ctx, parent.Name, opts, func(tx DB) error {
			root := parent.Query(tx).Where(parent.keys()[0]+" = ?", owner)
			if tx.cfg.Dialect != SQLite {
				root = root.ForUpdate()
			}
			if _, err := root.First(ctx); err != nil {
				return err
			}
			q := join.Query(tx).Where(left+" = ?", owner)
			current := q
			if tx.cfg.Dialect == MySQL && db.tx != nil {
				// Nested edits inherit the caller's isolation and possibly an earlier snapshot.
				current = q.ForUpdate()
			}
			rows, err := current.All(ctx)
			if err != nil {
				return err
			}
			have := make(map[B]bool, len(rows))
			want := make(map[B]bool, len(ids))
			keys := make([]any, 0, len(rows)+len(ids))
			for _, id := range ids {
				if !want[id] {
					keys = append(keys, id)
				}
				want[id] = true
			}
			for i := range rows {
				k := source(&rows[i])
				if replace && !want[k] && !have[k] {
					keys = append(keys, k)
				}
				have[k] = true
			}
			visible := map[B]bool{}
			for group := range slices.Chunk(keys, 500) {
				target := child.Query(tx).Where(child.keys()[0]+" IN ?", group...)
				if tx.cfg.Dialect != SQLite {
					target = target.ForUpdate()
				}
				found, err := Pluck[B](ctx, target, child.keys()[0])
				if err != nil {
					return err
				}
				for _, k := range found {
					visible[k] = true
				}
			}
			var insert []J
			for _, id := range ids {
				if !visible[id] {
					return ErrScope
				}
				if add && !have[id] {
					insert = append(insert, makeLink(owner, id))
					have[id] = true
				}
			}
			var remove []any
			for _, r := range rows {
				k := source(&r)
				if visible[k] && (replace && !want[k] || !add && want[k]) {
					remove = append(remove, k)
				}
			}
			for group := range slices.Chunk(remove, 500) {
				if _, err := q.Where(right+" IN ?", group...).Delete(ctx); err != nil {
					return err
				}
			}
			batch := join.Query(tx)
			// A generated keyless bridge has no assigned identity, even when a payload field comes first.
			_, batch.appendOnly = any((*J)(nil)).(interface{ Query(DB) KeylessQuery[J] })
			return batch.InsertManyWithoutIDs(ctx, insert)
		})
	}}
}
