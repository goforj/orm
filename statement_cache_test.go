package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"
)

// cacheConn distinguishes direct execution from prepared calls on one physical connection.
type cacheConn struct {
	driver.Conn
	prepares, closes, direct, executions int
}

// Close leaves the counters available after the test pool shuts down.
func (*cacheConn) Close() error { return nil }

// Prepare records the driver's work, including attempts that cannot populate the cache.
func (c *cacheConn) Prepare(text string) (driver.Stmt, error) {
	c.prepares++
	if text == "bad" {
		return nil, errors.New("cannot prepare")
	}
	return &cacheStmt{conn: c}, nil
}

// ExecContext detects direct execution when the statement budget is exhausted.
func (c *cacheConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.direct++
	return driver.RowsAffected(1), nil
}

// cacheStmt records lifetime and reuse independently of database/sql's own pooling.
type cacheStmt struct {
	driver.Stmt
	conn *cacheConn
}

// NumInput lets the fixture bind different values to a single statement.
func (*cacheStmt) NumInput() int { return 1 }

// Exec counts each use of an already prepared statement.
func (s *cacheStmt) Exec([]driver.Value) (driver.Result, error) {
	s.conn.executions++
	return driver.RowsAffected(1), nil
}

// Close counts physical releases to catch duplicate cleanup or leaked statements.
func (s *cacheStmt) Close() error {
	s.conn.closes++
	return nil
}

// TestStatementCacheBudget verifies admission, overflow, shared ownership and cleanup.
func TestStatementCacheBudget(t *testing.T) {
	conn := &cacheConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: SQLite})
	cached, closeCache := db.WithStatementCache(1)
	ctx := t.Context()
	if _, err := cached.conn().ExecContext(ctx, "bad", 1); err == nil {
		t.Fatal("missing prepare error")
	}
	for i, text := range []string{"first", "first", "second", "first"} {
		if _, err := cached.Primary().conn().ExecContext(ctx, text, i); err != nil {
			t.Fatal(err)
		}
	}
	if conn.prepares != 2 || conn.direct != 1 || conn.executions != 3 {
		t.Fatalf("unexpected cache behavior: %+v", conn)
	}
	for range 2 {
		if err := closeCache(); err != nil {
			t.Fatal(err)
		}
	}
	if conn.closes != 1 {
		t.Fatalf("driver closed %d statements", conn.closes)
	}
	if _, err := cached.conn().ExecContext(ctx, "first", 1); !errors.Is(err, sql.ErrTxDone) {
		t.Fatal(err)
	}
	if _, err := db.conn().ExecContext(ctx, "first", 1); err != nil || conn.direct != 2 {
		t.Fatal("original session affected", err)
	}
}

// TestStatementCacheSetup prevents invalid or nested caches from escaping their owner.
func TestStatementCacheSetup(t *testing.T) {
	for _, tc := range []struct {
		db       DB
		capacity int
	}{
		{DB{}, 0},
		{DB{pinned: true}, 1},
		{DB{invalid: true}, 1},
		{DB{prepared: &statements{}}, 1},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("accepted invalid statement cache")
				}
			}()
			tc.db.WithStatementCache(tc.capacity)
		}()
	}
}

// TestStatementCachePools keeps the same SQL on different pools bound to its own driver.
func TestStatementCachePools(t *testing.T) {
	first, second := &cacheConn{}, &cacheConn{}
	a := sql.OpenDB(batchConnector{conn: first})
	defer a.Close()
	b := sql.OpenDB(batchConnector{conn: second})
	defer b.Close()
	db := Open(a, Config{Dialect: SQLite, Resolve: func(_ context.Context, route Route) (*sql.DB, error) {
		if route.Shard == "second" {
			return b, nil
		}
		return a, nil
	}})
	cached, closeCache := db.WithStatementCache(2)
	defer closeCache()
	for _, shard := range []string{"first", "second", "second", "first"} {
		pinned, err := cached.Shard(shard).pin(t.Context(), "items", true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pinned.conn().ExecContext(t.Context(), "update", 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := closeCache(); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*cacheConn{first, second} {
		if conn.prepares != 1 || conn.executions != 2 || conn.closes != 1 {
			t.Fatalf("unexpected pool usage: %+v", conn)
		}
	}
}
