package orm

import (
	"context"
	"fmt"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Pivot edits one owner's membership in a generated many-to-many relationship.
type Pivot[K, T ~int64] struct {
	db                                                     *gorm.DB
	owner                                                  K
	parent, primary, target, targetPrimary, join, from, to string
}

// JoinMembership binds a generated model method to its owner's join rows.
func JoinMembership[K, T ~int64](db *gorm.DB, owner K, parent, primary, target, targetPrimary, join, from, to string) Pivot[K, T] {
	return Pivot[K, T]{db, owner, parent, primary, target, targetPrimary, join, from, to}
}

// Attach adds missing members and preserves existing join rows and their metadata.
func (p Pivot[K, T]) Attach(ctx context.Context, ids ...T) error {
	return p.reconcile(ctx, ids, false)
}

// Detach removes only the owner's join rows for the supplied members.
func (p Pivot[K, T]) Detach(ctx context.Context, ids ...T) error {
	return p.withOwner(ctx, func(tx *gorm.DB) error { return p.remove(tx, ids) })
}

// Replace makes the supplied IDs the owner's complete membership in one transaction.
func (p Pivot[K, T]) Replace(ctx context.Context, ids ...T) error {
	return p.reconcile(ctx, ids, true)
}

// Clear removes all join rows for this owner while preserving the target records.
func (p Pivot[K, T]) Clear(ctx context.Context) error {
	return p.withOwner(ctx, func(tx *gorm.DB) error { return p.members(tx).Delete(map[string]any{}).Error })
}

// withOwner scopes each edit to one transaction or a savepoint in the caller's transaction.
func (p Pivot[K, T]) withOwner(ctx context.Context, edit func(*gorm.DB) error) error {
	db := p.db.WithContext(ctx)
	db.Config.DisableNestedTransaction = false
	return db.Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		var owner []K
		if err := tx.Table(p.parent).Clauses(lock).Where(clause.Eq{Column: clause.Column{Name: p.primary}, Value: p.owner}).Pluck(p.primary, &owner).Error; err != nil {
			return err
		}
		if len(owner) == 0 {
			return fmt.Errorf("orm: pivot owner: %w", gorm.ErrRecordNotFound)
		}
		return edit(tx)
	})
}

// members starts a fresh statement with the owner predicate on every pivot write.
func (p Pivot[K, T]) members(tx *gorm.DB) *gorm.DB {
	return tx.Table(p.join).Where(clause.Eq{Column: clause.Column{Name: p.from}, Value: p.owner})
}

// remove bounds each delete by both the owner and the driver's parameter budget.
func (p Pivot[K, T]) remove(tx *gorm.DB, ids []T) error {
	for batch := range slices.Chunk(ids, 256) {
		if err := p.members(tx).Where(pivotFilter(p.to, batch)).Delete(map[string]any{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// reconcile keeps the original join rows for retained members, including any app-owned pivot data.
func (p Pivot[K, T]) reconcile(ctx context.Context, ids []T, replace bool) error {
	if replace && len(ids) == 0 {
		return p.Clear(ctx)
	}
	return p.withOwner(ctx, func(tx *gorm.DB) error {
		var current []T
		read := func() *gorm.DB { return p.members(tx).Clauses(clause.Locking{Strength: "UPDATE"}) }
		if replace {
			if err := read().Pluck(p.to, &current).Error; err != nil {
				return err
			}
		} else {
			for batch := range slices.Chunk(ids, 256) {
				var part []T
				if err := read().Where(pivotFilter(p.to, batch)).Pluck(p.to, &part).Error; err != nil {
					return err
				}
				current = append(current, part...)
			}
		}
		wanted := make(map[T]bool, len(ids))
		for _, id := range ids {
			wanted[id] = true
		}
		var remove []T
		for _, id := range current {
			if _, keep := wanted[id]; keep {
				wanted[id] = false
			} else if replace {
				remove = append(remove, id)
			}
		}
		if err := p.remove(tx, remove); err != nil {
			return err
		}
		var add []T
		for _, id := range ids {
			if wanted[id] {
				add = append(add, id)
				wanted[id] = false
			}
		}
		for batch := range slices.Chunk(add, 256) {
			var found []T
			if err := tx.Table(p.target).Clauses(clause.Locking{Strength: "SHARE"}).Where(pivotFilter(p.targetPrimary, batch)).Pluck(p.targetPrimary, &found).Error; err != nil {
				return err
			}
			if len(found) != len(batch) {
				return fmt.Errorf("orm: pivot target: %w", gorm.ErrRecordNotFound)
			}
			rows := make([]map[string]any, len(batch))
			for i, id := range batch {
				rows[i] = map[string]any{p.from: p.owner, p.to: id}
			}
			if err := tx.Table(p.join).Create(&rows).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// pivotFilter binds each ID while keeping the mapped column dialect-quoted.
func pivotFilter[T ~int64](column string, ids []T) clause.IN {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return clause.IN{Column: clause.Column{Name: column}, Values: out}
}
