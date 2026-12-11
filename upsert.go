package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Conflict names a database unique key and the non-key columns owned by the import.
// An empty Update list preserves every field of a matching record.
type Conflict struct {
	Columns []string
	Update  []string
}

// Upsert inserts row or updates only the columns named by conflict. It leaves row unchanged.
func (q Query[M, K, Q]) Upsert(ctx context.Context, row M, conflict Conflict) error {
	return q.UpsertMany(ctx, []M{row}, conflict)
}

// UpsertMany applies the import in input order and rolls back the entire batch on failure.
// Generated IDs stay unset unless the primary key itself is the explicit conflict target.
// The operation leaves the input slice unchanged.
func (q Query[M, K, Q]) UpsertMany(ctx context.Context, rows []M, conflict Conflict) error {
	return q.importRows(ctx, rows, conflict, nil)
}

// FindOrCreate inserts defaults or returns the persisted row matching the named unique key.
func (q Query[M, K, Q]) FindOrCreate(ctx context.Context, defaults M, columns ...string) (M, error) {
	var saved M
	err := q.importRows(ctx, []M{defaults}, Conflict{Columns: columns}, &saved)
	if err != nil {
		var zero M
		return zero, err
	}
	return saved, nil
}

// importRows uses one transaction for the write and optional read of the winning record.
func (q Query[M, K, Q]) importRows(ctx context.Context, rows []M, conflict Conflict, saved *M) error {
	db, err := q.keySource(ctx)
	if err != nil {
		return err
	}
	if len(conflict.Columns) == 0 {
		return errors.New("orm: missing unique conflict columns")
	}
	usingID := len(conflict.Columns) == 1 && conflict.Columns[0] == q.key.name
	seen := map[string]bool{}
	key := make([]clause.Column, len(conflict.Columns))
	for i, name := range conflict.Columns {
		key[i] = clause.Column{Name: name}
	}
	for index, group := range [][]string{conflict.Columns, conflict.Update} {
		for _, name := range group {
			if (index == 1 && q.primaryColumn(name)) || (name == q.key.name && !usingID) || !q.layout.writable(name) || seen[name] {
				return fmt.Errorf("orm: invalid or repeated conflict column %q", name)
			}
			seen[name] = true
		}
	}
	if len(rows) == 0 {
		return nil
	}
	txDB := db.WithContext(ctx)
	txDB.Config.DisableNestedTransaction = false
	work := func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "mysql" {
			if err := checkMySQLUnique(tx, q.layout.name, conflict.Columns); err != nil {
				return err
			}
		}
		on := clause.OnConflict{Columns: key, DoNothing: len(conflict.Update) == 0, DoUpdates: clause.AssignmentColumns(conflict.Update)}
		if len(on.DoUpdates) > 0 && q.layout.hidesDeleted(tx) {
			on.Where.Exprs = []clause.Expression{clause.Eq{Column: clause.Column{Table: q.layout.name, Name: q.layout.deleted}, Value: nil}}
		}
		for i := range rows {
			if err := q.importRow(tx, &rows[i], on, saved); err != nil {
				return fmt.Errorf("orm: import row %d: %w", i, err)
			}
		}
		return nil
	}
	_, outer := db.Statement.ConnPool.(gorm.TxCommitter)
	for attempt := 1; ; attempt++ {
		err := txDB.Transaction(work)
		var deadlock *mysql.MySQLError
		if outer || attempt >= 3 || !errors.As(err, &deadlock) || deadlock.Number != 1213 {
			return err
		}
		// InnoDB discarded the entire transaction. Only the owner may replay its work.
		if err := ctx.Err(); err != nil {
			return err
		}
	}
}

// importRow assigns only importer-owned values on conflict and optionally reads the stored result.
func (q Query[M, K, Q]) importRow(tx *gorm.DB, row *M, on clause.OnConflict, saved *M) error {
	usingID := on.Columns[0].Name == q.key.name
	id := *q.key.ref(row)
	var zero K
	if assignedKey[K]() && id == zero {
		return errors.New("orm: import requires a nonempty assigned ID")
	}
	if q.layout.compound == nil && !assignedKey[K]() && usingID != (id != zero) {
		return errors.New("orm: set an ID only when importing by primary key")
	}
	values := q.recordValues(row)
	if q.layout.compound != nil || usingID || assignedKey[K]() {
		q.includeKey(values, row)
	}
	match := make(map[string]any, len(on.Columns))
	for _, col := range on.Columns {
		v, err := driver.DefaultParameterConverter.ConvertValue(values[col.Name])
		if err != nil {
			return err
		}
		data, isBytes := v.([]byte)
		if v == nil || (isBytes && data == nil) {
			return fmt.Errorf("orm: NULL conflict column %q", col.Name)
		}
		match[col.Name] = v
		values[col.Name] = v
	}
	table := tx.Table(q.layout.name)
	if tx.Dialector.Name() == "mysql" {
		if err := q.importMySQL(table, values, match, on.DoUpdates); err != nil {
			return err
		}
	} else if err := table.Clauses(on).Create(&values).Error; err != nil {
		return err
	}
	if saved != nil {
		source := tx.Table(q.layout.name).Where(match)
		if tx.Dialector.Name() == "mysql" {
			source = source.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		record, err := firstRow(readInto(tx.Statement.Context, source, q.layout, q.key.name, nil, []M{}))
		if err != nil {
			return err
		}
		*saved = record
	}
	return nil
}

// importMySQL reconciles a duplicate against the requested key because MySQL cannot target an index.
func (q Query[M, K, Q]) importMySQL(table *gorm.DB, values, match map[string]any, columns clause.Set) error {
	err := table.Session(&gorm.Session{}).Create(&values).Error
	if err == nil {
		return nil
	}
	var duplicate *mysql.MySQLError
	if !errors.Is(err, gorm.ErrDuplicatedKey) && !(errors.As(err, &duplicate) && duplicate.Number == 1062) {
		return err
	}
	// A locking read sees the committed winner under MySQL's default repeatable-read isolation.
	lookupErr := lockExisting(table.Session(&gorm.Session{}).Where(match))
	if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return err
	}
	if lookupErr != nil {
		return lookupErr
	}
	if len(columns) == 0 {
		return nil
	}
	updates := make(map[string]any, len(columns))
	for _, assignment := range columns {
		name := assignment.Column.Name
		updates[name] = values[name]
	}
	return q.layout.active(table.Where(match)).Updates(updates).Error
}

// checkMySQLUnique verifies the complete key before a competing insert can be treated as a match.
func checkMySQLUnique(db *gorm.DB, table string, columns []string) error {
	var names []string
	err := db.Raw(`SELECT index_name FROM information_schema.statistics
		WHERE table_schema=DATABASE() AND table_name=? AND non_unique=0
		GROUP BY index_name HAVING COUNT(*)=? AND SUM(CASE WHEN column_name IN ? AND sub_part IS NULL THEN 1 ELSE 0 END)=?`, table, len(columns), columns, len(columns)).Scan(&names).Error
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("orm: %s has no unique index on %v", table, columns)
	}
	return nil
}
