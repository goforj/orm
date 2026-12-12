package orm

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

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
// The operation leaves the input slice unchanged. SQLite and PostgreSQL may
// combine rows in one statement. Use separate Upsert calls in a transaction
// if statement-level triggers must run once per input row.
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
	work := func(tx *gorm.DB) error {
		on := clause.OnConflict{Columns: key, DoNothing: len(conflict.Update) == 0, DoUpdates: clause.AssignmentColumns(conflict.Update)}
		if len(on.DoUpdates) > 0 && q.layout.hidesDeleted(tx) {
			on.Where.Exprs = []clause.Expression{clause.Eq{Column: clause.Column{Table: q.layout.name, Name: q.layout.deleted}, Value: nil}}
		}
		if isMySQL(tx) {
			if err := checkMySQLUnique(tx, q.layout.name, conflict.Columns); err != nil {
				return err
			}
			if len(rows) > 1 {
				if batch := prepareMySQLBatch(tx); batch != nil {
					defer batch.close()
					batch.update = new(mysqlStatement)
					batch.lookup = new(mysqlStatement)
					// Isolate the connection wrapper from later writes on the caller's transaction.
					tx = tx.WithContext(ctx)
					tx.Statement.ConnPool = batch
				}
			}
		} else if len(rows) > 1 {
			return q.importBatches(tx, rows, on)
		}
		// Reuse the table while GORM clones a fresh statement for each operation.
		table := tx.Table(q.layout.name).Session(&gorm.Session{})
		for i := range rows {
			if err := q.importRow(table, &rows[i], on, saved); err != nil {
				return fmt.Errorf("orm: import row %d: %w", i, err)
			}
		}
		return nil
	}
	_, outer := db.Statement.ConnPool.(gorm.TxCommitter)
	for attempt := 1; ; attempt++ {
		err := atomicWrite(ctx, db, work)
		var deadlock *mysql.MySQLError
		if outer || attempt >= 3 || !errors.As(err, &deadlock) || deadlock.Number != 1213 {
			return err
		}
		// InnoDB discarded the entire transaction. Only the owner may replay its work.
		if err := waitForImportRetry(ctx, attempt); err != nil {
			return err
		}
	}
}

// waitForImportRetry spreads competing writers across a short window after rollback.
// With two retries the combined requested delay is at most 36 ms.
func waitForImportRetry(ctx context.Context, attempt int) error {
	delay := time.Duration(1+rand.IntN(12*attempt)) * time.Millisecond
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// importValues freezes driver values so conflict checks and writes use the same representation.
func (q Query[M, K, Q]) importValues(row *M, columns []clause.Column) (map[string]any, error) {
	usingID := columns[0].Name == q.key.name
	id := *q.key.ref(row)
	var zero K
	if assignedKey[K]() && id == zero {
		return nil, errors.New("orm: import requires a nonempty assigned ID")
	}
	if q.layout.compound == nil && !assignedKey[K]() && usingID != (id != zero) {
		return nil, errors.New("orm: set an ID only when importing by primary key")
	}
	values := q.insertValues(row, nil)
	if usingID && !assignedKey[K]() {
		q.includeKey(values, row)
	}

	for _, col := range columns {
		v, err := driver.DefaultParameterConverter.ConvertValue(values[col.Name])
		if err != nil {
			return nil, err
		}
		data, isBytes := v.([]byte)
		if v == nil || (isBytes && data == nil) {
			return nil, fmt.Errorf("orm: NULL conflict column %q", col.Name)
		}
		if isBytes {
			v = slices.Clone(data)
		}
		values[col.Name] = v
	}
	return values, nil
}

// importBatches leaves all chunks in the caller's import transaction.
func (q Query[M, K, Q]) importBatches(tx *gorm.DB, rows []M, on clause.OnConflict) error {
	start := 0
	for batch := range slices.Chunk(rows, batchSize(len(q.layout.cols))) {
		values := make([]map[string]any, len(batch))
		for i := range batch {
			v, err := q.importValues(&batch[i], on.Columns)
			if err != nil {
				return fmt.Errorf("orm: import row %d: %w", start+i, err)
			}
			values[i] = v
		}
		if err := importChunk(tx, q.layout.name, values, on); err != nil {
			return fmt.Errorf("orm: import rows %d through %d: %w", start, start+len(batch)-1, err)
		}
		start += len(batch)
	}
	return nil
}

// importChunk isolates PostgreSQL's rejection of repeated updates to one target.
// Only the database can compare keys with the index's collation and trigger transformations.
func importChunk(tx *gorm.DB, table string, values []map[string]any, on clause.OnConflict) error {
	insert := func(db *gorm.DB) error {
		return batchStatement(db.Table(table).Clauses(on), values).Create(&values).Error
	}
	if !isPostgres(tx) || on.DoNothing || len(values) == 1 {
		return insert(tx)
	}
	err := tx.Transaction(insert)
	if err == nil {
		return nil
	}
	var state interface{ SQLState() string }
	if !errors.As(err, &state) || state.SQLState() != "21000" {
		return err
	}
	for i := range values {
		if err := tx.Table(table).Clauses(on).Create(&values[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// importRow reconciles MySQL conflicts or reads the stored result for FindOrCreate.
func (q Query[M, K, Q]) importRow(table *gorm.DB, row *M, on clause.OnConflict, saved *M) error {
	values, err := q.importValues(row, on.Columns)
	if err != nil {
		return err
	}
	mysqlWrite := isMySQL(table)
	var match conflictMatch
	if mysqlWrite || saved != nil {
		// GORM expands a byte slice in a map condition into IN, but a binary key is one value.
		match = make(conflictMatch, len(on.Columns))
		for i, col := range on.Columns {
			col.Table = table.Statement.Table
			v := values[col.Name]
			if data, ok := v.([]byte); ok {
				v = slices.Clone(data)
			}
			match[i] = clause.Eq{Column: col, Value: v}
		}
	}
	if mysqlWrite {
		if err := q.importMySQL(table, values, match, on.DoUpdates); err != nil {
			return err
		}
	} else if err := table.Clauses(on).Create(&values).Error; err != nil {
		return err
	}
	if saved != nil {
		source := match.scope(table)
		if mysqlWrite {
			source = source.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		record, err := firstRow(readInto(table.Statement.Context, source, q.layout, q.key.name, nil, []M{}))
		if err != nil {
			return err
		}
		*saved = record
	}
	return nil
}

// conflictMatch keeps the original target separate from callback-owned statements.
type conflictMatch []clause.Eq

// scope gives each update, lock and winner lookup its own mutable conditions.
func (match conflictMatch) scope(table *gorm.DB) *gorm.DB {
	exprs := make([]clause.Expression, len(match))
	for i, eq := range match {
		if data, ok := eq.Value.([]byte); ok {
			eq.Value = slices.Clone(data)
		}
		exprs[i] = eq
	}
	return table.Clauses(clause.Where{Exprs: exprs})
}

// importMySQL reconciles a duplicate against the requested key because MySQL cannot target an index.
func (q Query[M, K, Q]) importMySQL(table *gorm.DB, values map[string]any, match conflictMatch, columns clause.Set) error {
	err := table.Create(&values).Error
	if err == nil {
		return nil
	}
	var duplicate *mysql.MySQLError
	if !errors.Is(err, gorm.ErrDuplicatedKey) && !(errors.As(err, &duplicate) && duplicate.Number == 1062) {
		return err
	}
	if len(columns) > 0 {
		updates := make(map[string]any, len(columns))
		for _, assignment := range columns {
			name := assignment.Column.Name
			updates[name] = values[name]
		}
		result := q.layout.active(match.scope(table)).Updates(updates)
		if result.Error != nil || result.RowsAffected > 0 {
			return result.Error
		}
	}
	// Zero affected rows can mean an unchanged or hidden match, or an unrelated unique violation.
	lookupErr := lockExisting(match.scope(table))
	if errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return err
	}
	return lookupErr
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
