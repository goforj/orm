package orm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// loadScope holds the constraints for one edge, including repeated requests sharing that edge.
type loadScope struct {
	limit *int
	where []preloadFilter
	order []clause.OrderByColumn
}

// preloadFilter retains bound arguments until the caller supplies a connection.
type preloadFilter struct {
	sql  string
	args []any
}

// childPlan carries the target's selection separately from its descendants.
type childPlan[C any] struct {
	children []Relation[C]
	scope    loadScope
}

// merge preserves call order and leaves independent query branches untouched.
func (s loadScope) merge(other loadScope) loadScope {
	if other.limit != nil {
		s.limit = other.limit
	}
	if len(other.where) > 0 {
		s.where = append(slices.Clip(s.where), other.where...)
	}
	if len(other.order) > 0 {
		s.order = append(slices.Clip(s.order), other.order...)
	}
	return s
}

// Where restricts the selected relationship with a bound SQL condition and keeps every matching root.
// Slice arguments follow the same ownership rules as Query.Where.
func (p Preload[Q, M]) Where(sql string, args ...any) Preload[Q, M] {
	if strings.TrimSpace(sql) == "" {
		return p
	}
	return p.withScope(loadScope{where: []preloadFilter{{sql, filterArgs(args)}}})
}

// Limit caps the number of matching children per owner after ordering.
// Zero loads empty collections. A negative limit removes the cap.
// When several paths select the same collection, the last explicit limit wins.
func (p Preload[Q, M]) Limit(n int) Preload[Q, M] {
	return p.withScope(loadScope{limit: &n})
}

// OrderBy sorts this relationship's targets by a mapped database column.
func (p Preload[Q, M]) OrderBy(column string) Preload[Q, M] {
	return p.withScope(loadScope{order: []clause.OrderByColumn{{Column: clause.Column{Name: column}}}})
}

// OrderByDesc sorts this relationship's targets in descending order.
func (p Preload[Q, M]) OrderByDesc(column string) Preload[Q, M] {
	return p.withScope(loadScope{order: []clause.OrderByColumn{{Column: clause.Column{Name: column}, Desc: true}}})
}

// withScope defers binding until the model path has a connection.
func (p Preload[Q, M]) withScope(s loadScope) Preload[Q, M] {
	if p == nil {
		return nil
	}
	return func(q Q) Relation[M] {
		r := p(q)
		if r == nil {
			return nil
		}
		return r.scoped(s)
	}
}

// scoped keeps conditions on the slot through nested selection.
func (r *slot[P, C]) scoped(s loadScope) Relation[P] {
	if len(s.where) == 0 && len(s.order) == 0 && s.limit == nil {
		return r
	}
	next := *r
	next.scope = next.scope.merge(s)
	return &next
}

// scoped records conditions on the generated path before common prefixes merge.
func (p preloadPath[P, C, Q]) scoped(s loadScope) Relation[P] {
	p.scope = p.scope.merge(s)
	return p
}

// filtersTargets distinguishes a hidden record from a dangling foreign key.
func (t *layout[M]) filtersTargets(db *gorm.DB, scope loadScope) bool {
	return len(scope.where) > 0 || t.hidesDeleted(db)
}

// scopePredicates binds each child condition to its target layout.
func scopePredicates[M any](db *gorm.DB, t *layout[M], s loadScope) []Predicate[M] {
	var out []Predicate[M]
	for _, filter := range s.where {
		if expr := groupedCondition(db, filter.sql, filter.args); expr != nil {
			out = append(out, Predicate[M]{owner: t, expr: expr})
		}
	}
	return out
}

// load traverses descendants after the target cursor has closed.
func (p childPlan[C]) load(ctx context.Context, db *gorm.DB, t *layout[C], rows []C) error {
	for _, r := range p.children {
		if r == nil || r.owner() != t {
			return errors.New("orm: nested relation belongs to another table")
		}
		if len(rows) > 0 {
			if err := r.load(ctx, db, rows); err != nil {
				return err
			}
		}
	}
	return nil
}

// orderedThrough queries targets in database order for each batch of owners.
// A join subquery keeps all of one owner's targets in one sort even across key batches.
func orderedThrough[A, B, J any, AK, BK Key](ctx context.Context, db *gorm.DB, parents []A, out *Many[A, B, AK], from Column[J, AK], to Column[J, BK], target Column[B, BK], plan childPlan[B]) error {
	filtered := target.table.filtersTargets(db, plan.scope)
	for batch := range slices.Chunk(parents, keyBatchSize) {
		links, err := readLinks(ctx, db, batch, out.key, from, to)
		if err != nil {
			return err
		}
		owners := make(map[BK][]int)
		keys := make([]any, len(batch))
		children := make([][]B, len(batch))
		for i := range batch {
			key := *out.key.ref(&batch[i])
			keys[i] = key
			members := links[key]
			if filtered {
				children[i] = []B{}
			} else {
				children[i] = make([]B, 0, len(members))
			}
			for _, id := range members {
				owners[id] = append(owners[id], i)
			}
		}
		if len(owners) > 0 {
			sub := db.WithContext(ctx).Table(from.table.name).Clauses(clause.Select{Columns: []clause.Column{{Name: to.name}}}).Where(from.in(keys).expr)
			filters := append(scopePredicates(db, target.table, plan.scope), Predicate[B]{owner: target.table, expr: clause.Expr{SQL: "? IN (?)", Vars: []any{clause.Column{Name: target.name}, sub}}})
			rows, err := readInto(ctx, db, target.table, target.name, filters, []B{}, plan.scope.order...)
			if err != nil {
				return err
			}
			if err := plan.load(ctx, db, target.table, rows); err != nil {
				return err
			}
			for i := range rows {
				id := *target.ref(&rows[i])
				for _, owner := range owners[id] {
					children[owner] = append(children[owner], rows[i])
				}
				delete(owners, id)
			}
			if len(owners) > 0 && !filtered {
				return fmt.Errorf("orm: missing join target in %s", target.table.name)
			}
		}
		for i := range batch {
			out.assign(&batch[i], children[i])
		}
	}
	return nil
}
