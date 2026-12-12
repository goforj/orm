package orm

import (
	"context"
	"database/sql"
	"strings"
	"sync"

	"gorm.io/gorm"
)

// mysqlBatch keeps prepared statements on their original transaction.
type mysqlBatch struct {
	*sql.Tx
	parent *gorm.DB
	insert mysqlStatement
	update *mysqlStatement
	lookup *mysqlStatement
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

// prepare reuses only identical SQL and leaves unsupported statements to the driver.
func (s *mysqlStatement) prepare(ctx context.Context, tx *sql.Tx, query string) *sql.Stmt {
	s.once.Do(func() {
		s.query = query
		s.stmt, _ = tx.PrepareContext(ctx, query)
	})
	if query != s.query {
		return nil
	}
	return s.stmt
}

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
		if stmt := cached.prepare(ctx, b.Tx, query); stmt != nil {
			return stmt.ExecContext(ctx, args...)
		}
	}
	return b.Tx.ExecContext(ctx, query, args...)
}

// QueryContext reuses the locking existence check for unchanged or ignored duplicates.
func (b *mysqlBatch) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if b.lookup != nil && len(args) > 0 && strings.HasPrefix(query, "SELECT 1 FROM ") && strings.HasSuffix(query, " FOR UPDATE") {
		if stmt := b.lookup.prepare(ctx, b.Tx, query); stmt != nil {
			return stmt.QueryContext(ctx, args...)
		}
	}
	return b.Tx.QueryContext(ctx, query, args...)
}

// close releases server resources even when the caller keeps its transaction open.
func (b *mysqlBatch) close() {
	for _, cached := range [...]*mysqlStatement{&b.insert, b.update, b.lookup} {
		if cached != nil && cached.stmt != nil {
			cached.stmt.Close()
		}
	}
}
