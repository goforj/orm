package orm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// InsertDirect imports mapped scalar values atomically through the SQL driver.
// It skips GORM callbacks, scopes and generated ID retrieval. Use InsertManyWithoutIDs
// for registered create callbacks. Neither path invokes model hooks.
// Use an unfiltered database or transaction.
func (t Table[M, K]) InsertDirect(ctx context.Context, rows []M) error {
	db, err := t.batchSource(ctx, rows)
	if err != nil || len(rows) == 0 {
		return err
	}
	if db.DryRun || len(db.Statement.Clauses) != 0 || len(db.Statement.Selects) != 0 || len(db.Statement.Omits) != 0 {
		return errors.New("orm: direct insert requires a live connection without GORM clauses")
	}
	names, fields := t.directColumns()
	// Small statements keep SQLite parsing cheap. Servers amortize a round trip over more rows.
	size := 128
	if isPostgres(db) || isMySQL(db) {
		size = 1024
	}
	size = min(size, len(rows), 32766/max(1, len(names)))
	if size == 0 {
		return errors.New("orm: too many direct insert columns")
	}
	if len(names) == 0 {
		size = 1
	}
	return atomicWrite(ctx, db, func(tx *gorm.DB) error {
		args := make([]any, 0, size*len(names))
		var query string
		for batch := range slices.Chunk(rows, size) {
			args = args[:0]
			for i := range batch {
				if k := t.layout.compound; k != nil {
					args = append(args, k.values(*t.key.ref(&batch[i]))...)
				}
				for _, index := range fields {
					args = append(args, t.layout.cols[index].insertValue(&batch[i]))
				}
			}
			if query == "" || len(batch) < size {
				query = directSQL(tx, t.layout.name, names, len(batch), args)
			}
			result, err := tx.Statement.ConnPool.ExecContext(ctx, query, args...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != int64(len(batch)) {
				return fmt.Errorf("orm: inserted %d of %d rows", n, len(batch))
			}
		}
		return nil
	})
}

// directColumns keeps assigned composite keys first, including keys without separate field mappings.
func (t Table[M, K]) directColumns() ([]string, []int) {
	names := make([]string, 0, len(t.layout.cols))
	if k := t.layout.compound; k != nil {
		names = append(names, k.columns...)
	}
	skipKey := t.layout.compound != nil || !assignedKey[K]()
	fields := make([]int, 0, len(t.layout.cols))
	for i, c := range t.layout.cols {
		if c.behavior == generatedColumn || (skipKey && t.primaryColumn(c.name)) {
			continue
		}
		names = append(names, c.name)
		fields = append(fields, i)
	}
	return names, fields
}

// directSQL builds one parameterized statement per batch shape using the active dialect.
func directSQL(db *gorm.DB, table string, names []string, count int, args []any) string {
	var sql strings.Builder
	sql.Grow(40 + len(args)*5)
	sql.WriteString("INSERT INTO ")
	db.Dialector.QuoteTo(&sql, table)
	if len(names) == 0 {
		if isMySQL(db) {
			sql.WriteString(" () VALUES ()")
		} else {
			sql.WriteString(" DEFAULT VALUES")
		}
		return sql.String()
	}
	sql.WriteString(" (")
	for i, name := range names {
		if i > 0 {
			sql.WriteByte(',')
		}
		db.Dialector.QuoteTo(&sql, name)
	}
	sql.WriteString(") VALUES ")
	// Reuse the digit buffer instead of allocating a decimal string per PostgreSQL parameter.
	postgres := isPostgres(db)
	var digits [20]byte
	stmt := gorm.Statement{DB: db}
	for i := range count {
		if i > 0 {
			sql.WriteByte(',')
		}
		sql.WriteByte('(')
		for j := range names {
			if j > 0 {
				sql.WriteByte(',')
			}
			n := i*len(names) + j
			if postgres {
				sql.WriteByte('$')
				sql.Write(strconv.AppendInt(digits[:0], int64(n+1), 10))
				continue
			}
			stmt.Vars = args[:n+1]
			db.Dialector.BindVarTo(&sql, &stmt, args[n])
		}
		sql.WriteByte(')')
	}
	return sql.String()
}
