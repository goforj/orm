package orm

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeletedAt marks a nullable timestamp as the model's soft deletion column during generation.
type DeletedAt = *time.Time

// SoftDeleteField binds a lifecycle timestamp that only Delete and Restore may write.
func SoftDeleteField[M any, K comparable](t Table[M, K], name string, ref func(*M) *DeletedAt) Column[M, DeletedAt] {
	if t.layout.deleted != "" {
		panic("orm: multiple soft deletion timestamps")
	}
	t.layout.deleted = name
	return mapField(t, name, ref, lifecycleColumn)
}

// hidesDeleted reports whether this table contributes a visibility filter to the query.
func (t *layout[M]) hidesDeleted(db *gorm.DB) bool {
	return t.deleted != "" && !db.Statement.Unscoped
}

// active applies model visibility to root, aggregate and association reads on the caller's transaction.
func (t *layout[M]) active(db *gorm.DB) *gorm.DB {
	if t.hidesDeleted(db) {
		return db.Where(clause.Eq{Column: clause.Column{Name: t.deleted}, Value: nil})
	}
	return db
}

// deleteRows timestamps active rows once while preserving physical deletes on ordinary models.
func (t *layout[M]) deleteRows(db *gorm.DB) *gorm.DB {
	if t.deleted == "" {
		return db.Delete(map[string]any{})
	}
	return db.Where(clause.Eq{Column: clause.Column{Name: t.deleted}, Value: nil}).UpdateColumn(t.deleted, db.NowFunc().UTC())
}

// Restore makes a deleted record visible again and returns gorm.ErrRecordNotFound for an active or absent key.
func (t Table[M, K]) Restore(ctx context.Context, id K) error {
	db, err := t.keySource(ctx)
	if err != nil {
		return err
	}
	result, err := t.layout.restoreRows(db.WithContext(ctx).Table(t.layout.name).Where(t.key.Eq(id).expr))
	if err != nil {
		return err
	}
	return affected(result)
}

// RestoreWhere restores deleted rows matching the supplied predicates and reports the affected count.
func (q Query[M, K, Q]) RestoreWhere(ctx context.Context) (int64, error) {
	stmt, err := q.filteredWrite(ctx, "restore")
	if err != nil {
		return 0, err
	}
	result, err := q.layout.restoreRows(stmt)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected, result.Error
}

// restoreRows clears the timestamp only for records that are currently deleted.
func (t *layout[M]) restoreRows(db *gorm.DB) (*gorm.DB, error) {
	if t.deleted == "" {
		return nil, errors.New("orm: restore requires a soft deletion column")
	}
	return db.Where(clause.Neq{Column: clause.Column{Name: t.deleted}, Value: nil}).UpdateColumn(t.deleted, nil), nil
}
