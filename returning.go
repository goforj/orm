package orm

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/clause"
)

// InsertReturning inserts a value and returns its mapped scalar fields, including generated columns.
// Name any defaulted columns to omit. The input remains unchanged. MySQL reads the row by key
// in the same transaction. SQLite and PostgreSQL return the insert's image before AFTER triggers.
func (t Table[M, K]) InsertReturning(ctx context.Context, row M, defaults ...string) (M, error) {
	var zero M
	if err := t.validateDefaults(defaults); err != nil {
		return zero, err
	}
	if err := t.validateInsertKey(&row); err != nil {
		return zero, err
	}
	db, err := t.keySource(ctx)
	if err != nil {
		return zero, err
	}
	var saved M
	err = writeSession(ctx, db).Transaction(func(tx *gorm.DB) error {
		var err error
		saved, err = t.returningRow(ctx, tx, &row, defaults)
		return err
	})
	if err != nil {
		return zero, err
	}
	return saved, nil
}

// returningRow scans through the model's codecs before the write can commit.
func (t Table[M, K]) returningRow(ctx context.Context, tx *gorm.DB, row *M, defaults []string) (M, error) {
	if tx.Dialector.Name() == "mysql" {
		if err := t.insertRow(ctx, tx, row, defaults); err != nil {
			var zero M
			return zero, err
		}
		match := t.key.Eq(*t.key.ref(row))
		return firstRow(readInto(ctx, tx, t.layout, t.key.name, []Predicate[M]{match}, nil))
	}
	values := callbacks.ConvertMapToValuesForCreate(tx.Statement, t.insertValues(row, defaults))
	stmt := tx.Raw("INSERT INTO ? ? ?", clause.Table{Name: t.layout.name}, values,
		clause.Returning{Columns: t.layout.columns()})
	return firstRow(t.layout.scanInto(stmt, nil))
}
