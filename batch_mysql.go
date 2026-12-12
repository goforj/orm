package orm

import (
	"context"
	"database/sql"
	"strings"
	"sync"

	"gorm.io/gorm"
)

// mysqlBatch keeps prepared writes on their original transaction and leaves reads untouched.
type mysqlBatch struct {
	*sql.Tx
	parent *gorm.DB
	insert mysqlStatement
	update *mysqlStatement
}

// mysqlStatement prepares one SQL shape per operation, even if a callback issues other statements.
type mysqlStatement struct {
	once  sync.Once
	query string
	stmt  *sql.Stmt
}

// prepareMySQLBatch leaves application-provided pools and GORM's prepared sessions in control.
func prepareMySQLBatch(tx *gorm.DB) *mysqlBatch {
	raw, ok := tx.Statement.ConnPool.(*sql.Tx)
	if !ok {
		return nil
	}
	return &mysqlBatch{Tx: raw, parent: tx}
}

// GetDBConn preserves access to the underlying pool for GORM callbacks.
func (b *mysqlBatch) GetDBConn() (*sql.DB, error) { return b.parent.DB() }

// ExecContext falls back to ordinary execution if preparation fails or a callback changes the SQL.
func (b *mysqlBatch) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var cached *mysqlStatement
	if len(args) > 0 {
		switch {
		case strings.HasPrefix(query, "INSERT "):
			cached = &b.insert
		case strings.HasPrefix(query, "UPDATE "):
			cached = b.update
		}
	}
	if cached != nil {
		cached.once.Do(func() {
			cached.query = query
			cached.stmt, _ = b.Tx.PrepareContext(ctx, query)
		})
		if cached.stmt != nil && query == cached.query {
			return cached.stmt.ExecContext(ctx, args...)
		}
	}
	return b.Tx.ExecContext(ctx, query, args...)
}

// close releases server resources even when the caller keeps its transaction open.
func (b *mysqlBatch) close() {
	if b.insert.stmt != nil {
		b.insert.stmt.Close()
	}
	if b.update != nil && b.update.stmt != nil {
		b.update.stmt.Close()
	}
}
