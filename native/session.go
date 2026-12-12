package native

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

// Prepared reuses up to capacity statements on the current transaction for the duration of fn.
// Additional shapes execute directly. A captured session cannot be used after fn returns.
func (d DB) Prepared(capacity int, fn func(DB) error) (err error) {
	if d.invalid || d.tx == nil || d.prepared != nil || capacity <= 0 {
		return errors.New("native: prepared scope needs a transaction and positive capacity")
	}
	cache := &statements{tx: d.tx, capacity: capacity, items: make(map[string]*sql.Stmt)}
	d.prepared = cache
	defer func() { err = errors.Join(err, cache.close()) }()
	return fn(d)
}

type statements struct {
	tx       *sql.Tx
	mu       sync.Mutex
	capacity int
	items    map[string]*sql.Stmt
}

// close invalidates the scope before returning control to the transaction owner.
func (s *statements) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	for _, stmt := range s.items {
		err = errors.Join(err, stmt.Close())
	}
	s.items = nil
	return err
}

// lookup never evicts a statement while a cursor could still depend on it.
func (s *statements) lookup(ctx context.Context, text string) (*sql.Stmt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		return nil, sql.ErrTxDone
	}
	if stmt := s.items[text]; stmt != nil {
		return stmt, nil
	}
	if len(s.items) >= s.capacity {
		return nil, nil
	}
	stmt, err := s.tx.PrepareContext(ctx, text)
	if err != nil {
		return nil, err
	}
	s.items[text] = stmt
	return stmt, nil
}

// ExecContext binds a reusable write when the statement budget permits it.
func (s *statements) ExecContext(ctx context.Context, text string, args ...any) (sql.Result, error) {
	stmt, err := s.lookup(ctx, text)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return s.tx.ExecContext(ctx, text, args...)
	}
	return stmt.ExecContext(ctx, args...)
}

// QueryContext returns a cursor owned by the operation that requested it.
func (s *statements) QueryContext(ctx context.Context, text string, args ...any) (*sql.Rows, error) {
	stmt, err := s.lookup(ctx, text)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return s.tx.QueryContext(ctx, text, args...)
	}
	return stmt.QueryContext(ctx, args...)
}

// scanRow preserves preparation failures before a single-row scan.
func (d DB) scanRow(ctx context.Context, dest any, text string, args ...any) error {
	if d.prepared != nil {
		stmt, err := d.prepared.lookup(ctx, text)
		if err != nil {
			return err
		}
		if stmt != nil {
			return stmt.QueryRowContext(ctx, args...).Scan(dest)
		}
	}
	if d.tx != nil {
		return d.tx.QueryRowContext(ctx, text, args...).Scan(dest)
	}
	return d.pool.QueryRowContext(ctx, text, args...).Scan(dest)
}
