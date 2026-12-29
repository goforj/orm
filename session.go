package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
)

// Replicas selects one reader per graph. A failed query is returned without switching endpoints.
// With no readers the primary serves both reads and writes.
func Replicas(primary *sql.DB, readers ...*sql.DB) Resolver {
	readers = slices.Clone(readers)
	var index atomic.Uint64
	return func(_ context.Context, r Route) (*sql.DB, error) {
		if r.Write || len(readers) == 0 {
			return primary, nil
		}
		return readers[(index.Add(1)-1)%uint64(len(readers))], nil
	}
}

// WithStatementCache returns a pool session that shares prepared statements across calls.
// Call it once during setup and pass the returned DB to application code. After callers
// finish, call the returned function to release the statements. The original DB and
// its pools remain usable. Copies of the cached session expire together.
//
// The first capacity distinct (pool, SQL) pairs are retained. Other queries run
// directly. Transactions bypass pool statements and can use their own Prepared scope.
// WithStatementCache panics for a nonpositive capacity or a pinned or prepared session.
func (d DB) WithStatementCache(capacity int) (DB, func() error) {
	if capacity <= 0 || d.pinned || d.invalid || d.prepared != nil {
		panic("orm: statement cache needs an unpinned pool session and positive capacity")
	}
	cache := d.newStatements(capacity)
	cache.shared = true
	d.prepared = cache
	return d, cache.close
}

// Prepared reuses up to capacity statements across resolved pools or on the current transaction.
// Transactions opened within a pool scope bypass the pool cache.
// Additional shapes execute directly. A captured session cannot be used after fn returns.
func (d DB) Prepared(capacity int, fn func(DB) error) (err error) {
	if d.invalid || fn == nil || capacity <= 0 || (d.prepared != nil && !d.prepared.shared) {
		return errors.New("orm: prepared scope needs a callback and positive capacity")
	}
	if d.prepared != nil && d.prepared.closed.Load() {
		return sql.ErrTxDone
	}
	cache := d.newStatements(capacity)
	d.prepared = cache
	defer func() { err = errors.Join(err, cache.close()) }()
	return fn(d)
}

// newStatements keeps the session's usual executor boxed once for all cache hits.
func (d DB) newStatements(capacity int) *statements {
	s := &statements{tx: d.tx, capacity: capacity, items: make(map[statementKey]*sql.Stmt)}
	s.conn = preparedConn{executor: d.pool, cache: s}
	if d.tx != nil {
		s.conn.executor = d.tx
	}
	return s
}

type statements struct {
	conn     preparedConn
	shared   bool
	closed   atomic.Bool
	tx       *sql.Tx
	mu       sync.Mutex
	capacity int
	items    map[statementKey]*sql.Stmt
}

// close invalidates the scope before returning control to the transaction owner.
func (s *statements) close() error {
	s.mu.Lock()
	s.closed.Store(true)
	items := s.items
	s.items = nil
	s.mu.Unlock()
	var err error
	for _, stmt := range items {
		if stmt != nil {
			err = errors.Join(err, stmt.Close())
		}
	}
	return err
}

type statementKey struct {
	owner executor
	text  string
}

type preparedConn struct {
	executor
	cache *statements
}

// lookup separates identical SQL on different pools and never holds the lock while waiting for a connection.
func (c preparedConn) lookup(ctx context.Context, text string) (*sql.Stmt, error) {
	s := c.cache
	key := statementKey{c.executor, text}
	s.mu.Lock()
	if s.items == nil {
		s.mu.Unlock()
		return nil, sql.ErrTxDone
	}
	if stmt, exists := s.items[key]; exists || len(s.items) >= s.capacity {
		s.mu.Unlock()
		return stmt, nil
	}
	// Reserve a slot. Concurrent callers use their own connection directly
	// while the first prepare waits for a free connection.
	s.items[key] = nil
	s.mu.Unlock()
	stmt, err := c.PrepareContext(ctx, text)
	s.mu.Lock()
	if err != nil {
		delete(s.items, key)
		s.mu.Unlock()
		return nil, err
	}
	if s.items == nil {
		s.mu.Unlock()
		stmt.Close()
		return nil, sql.ErrTxDone
	}
	s.items[key] = stmt
	s.mu.Unlock()
	return stmt, nil
}

// ExecContext binds a reusable write when the statement budget permits it.
func (s preparedConn) ExecContext(ctx context.Context, text string, args ...any) (sql.Result, error) {
	if s.cache == nil {
		return s.executor.ExecContext(ctx, text, args...)
	}
	stmt, err := s.lookup(ctx, text)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return s.executor.ExecContext(ctx, text, args...)
	}
	return stmt.ExecContext(ctx, args...)
}

// QueryContext returns a cursor owned by the operation that requested it.
func (s preparedConn) QueryContext(ctx context.Context, text string, args ...any) (*sql.Rows, error) {
	if s.cache == nil {
		return s.executor.QueryContext(ctx, text, args...)
	}
	stmt, err := s.lookup(ctx, text)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return s.executor.QueryContext(ctx, text, args...)
	}
	return stmt.QueryContext(ctx, args...)
}

// scanRow preserves preparation failures before a single-row scan.
func (d DB) scanRow(ctx context.Context, text string, args []any, dest ...any) error {
	trace := d.traceSQL(ctx, text, args)
	err := d.fetchRow(ctx, text, args, dest...)
	trace.single(err)
	return err
}

// scanDirect keeps transaction metadata queries outside the prepared cache.
func (d DB) scanDirect(ctx context.Context, text string, dest ...any) error {
	trace := d.traceSQL(ctx, text, nil)
	err := d.tx.QueryRowContext(ctx, text).Scan(dest...)
	trace.single(err)
	return err
}

// fetchRow binds a single result on the selected pool or transaction.
func (d DB) fetchRow(ctx context.Context, text string, args []any, dest ...any) error {
	if entry := d.automaticStatement(ctx, text, args); entry != nil {
		return entry.scan(ctx, args, dest)
	}
	if c := d.execution(); c.cache != nil {
		stmt, err := c.lookup(ctx, text)
		if err != nil {
			return err
		}
		if stmt != nil {
			return scanPreparedRow(ctx, stmt, args, dest...)
		}
	}
	if d.tx != nil {
		return d.tx.QueryRowContext(ctx, text, args...).Scan(dest...)
	}
	return d.pool.QueryRowContext(ctx, text, args...).Scan(dest...)
}

// scanPreparedRow avoids a temporary sql.Row on prepared counts and generated keys.
// Other destinations keep database/sql's single-row rules, including its RawBytes checks.
func scanPreparedRow(ctx context.Context, stmt *sql.Stmt, args []any, dest ...any) error {
	var number *int64
	if len(dest) == 1 {
		number, _ = dest[0].(*int64)
	}
	if number == nil {
		return stmt.QueryRowContext(ctx, args...).Scan(dest...)
	}
	rows, err := stmt.QueryContext(ctx, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(number); err != nil {
		return err
	}
	// Close can still report a server error after the first row.
	return rows.Close()
}
