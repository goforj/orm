package orm

import (
	"context"
	"database/sql"
	"strings"
	"sync"

	"gorm.io/gorm"
)

// mysqlBatch reuses one insert on the transaction that owns each LastInsertId result.
type mysqlBatch struct {
	*sql.Tx
	parent *gorm.DB
	once   sync.Once
	query  string
	stmt   *sql.Stmt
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

// ExecContext prepares only the first insert shape. Other callback SQL, variable expressions
// and connections that cannot prepare the statement retain the driver's normal execution path.
func (b *mysqlBatch) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if len(args) > 0 && strings.HasPrefix(query, "INSERT ") {
		b.once.Do(func() {
			b.query = query
			b.stmt, _ = b.Tx.PrepareContext(ctx, query)
		})
		if b.stmt != nil && query == b.query {
			return b.stmt.ExecContext(ctx, args...)
		}
	}
	return b.Tx.ExecContext(ctx, query, args...)
}

// close releases server resources even when the caller keeps its transaction open.
func (b *mysqlBatch) close() {
	if b.stmt != nil {
		b.stmt.Close()
	}
}
