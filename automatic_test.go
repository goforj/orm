package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// TestReadCacheBudget exercises the pool and process budgets independently of server limits.
func TestReadCacheBudget(t *testing.T) {
	c := readCache{items: make(map[readKey]*readStatement), counts: make(map[*sql.DB]int), seed: maphash.MakeSeed(), scheduled: true}
	var drivers []*cacheConn
	for i := range maxReadStatements / maxPoolReads {
		conn := &cacheConn{}
		pool := sql.OpenDB(batchConnector{conn: conn})
		defer pool.Close()
		drivers = append(drivers, conn)
		for j := range maxPoolReads {
			name := fmt.Sprintf("select %d", j)
			if c.acquire(t.Context(), pool, name) != nil {
				t.Fatal("prepared on first use")
			}
			entry := c.acquire(t.Context(), pool, name)
			if entry == nil {
				t.Fatal(i, j)
			}
			c.release(entry, false)
			hit := c.acquire(t.Context(), pool, name)
			if hit != entry {
				t.Fatal("failed to reuse")
			}
			c.release(hit, false)
		}
		for range 3 {
			if c.acquire(t.Context(), pool, "overflow") != nil {
				t.Fatal("pool overflow")
			}
		}
	}
	extra := sql.OpenDB(batchConnector{conn: &cacheConn{}})
	defer extra.Close()
	for range 3 {
		if c.acquire(t.Context(), extra, "overflow") != nil {
			t.Fatal("global overflow")
		}
	}
	c.expire(time.Time{})
	if len(c.items) != maxReadStatements {
		t.Fatal(len(c.items))
	}
	c.expire(time.Now().Add(time.Hour))
	c.sweep()
	if len(c.items) != 0 || len(c.counts) != 0 || c.scheduled {
		t.Fatal("idle entries retained")
	}
	for _, d := range drivers {
		if d.prepares != maxPoolReads || d.closes != d.prepares {
			t.Fatal(d)
		}
	}
}

// readProbe distinguishes execution errors from a rejected prepare.
type readProbe struct {
	cacheConn
	fail bool
}

// Prepare simulates a server that cannot cache a particular statement.
func (c *readProbe) Prepare(text string) (driver.Stmt, error) {
	c.prepares++
	if text == "panic" {
		panic("prepare")
	}
	if text == "bad" {
		return nil, errors.New("unsupported")
	}
	return &readProbeStmt{cacheStmt{conn: &c.cacheConn}, c}, nil
}

// QueryContext records every direct fallback before returning its argument.
func (c *readProbe) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	c.direct++
	return &readProbeRows{value: args[0].Value}, nil
}

// readProbeStmt lets the test detect an accidental retry after execution.
type readProbeStmt struct {
	cacheStmt
	owner *readProbe
}

// Query exposes the current binding rather than the value used during admission.
func (s *readProbeStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.owner.executions++
	if s.owner.fail {
		return nil, io.ErrUnexpectedEOF
	}
	return &readProbeRows{value: args[0]}, nil
}

// readProbeRows keeps one value alive while an idle statement is removed.
type readProbeRows struct{ value driver.Value }

// Columns mirrors a scalar projection.
func (*readProbeRows) Columns() []string { return []string{"id"} }

// Close has no external resources to reclaim.
func (*readProbeRows) Close() error { return nil }

// Next returns the binding once per cursor.
func (r *readProbeRows) Next(dst []driver.Value) error {
	if r.value == nil {
		return io.EOF
	}
	dst[0], r.value = r.value, nil
	return nil
}

// TestAutomaticReads verifies admission, immutable bindings, cleanup and error propagation.
func TestAutomaticReads(t *testing.T) {
	conn := &readProbe{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	ctx := t.Context()
	var n int
	for i, text := range []string{"bad", "bad", "select ?", "select ?", "select ?"} {
		if err := Open(pool, Config{Dialect: MySQL}).scanRow(ctx, text, []any{i}, &n); err != nil || n != i {
			t.Fatal(err, n)
		}
	}
	if conn.prepares != 2 || conn.direct != 3 || conn.executions != 2 {
		t.Fatal(conn)
	}
	conn.fail = true
	if _, err := db.modelRows(ctx, "select ?", 6); !errors.Is(err, io.ErrUnexpectedEOF) || conn.direct != 3 || conn.executions != 3 {
		t.Fatal(err, conn)
	}
	conn.fail = false
	if conn.closes != 1 {
		t.Fatal("failed statement retained", conn)
	}
	if err := db.scanRow(ctx, "select ?", []any{5}, &n); err != nil || n != 5 || conn.direct != 4 {
		t.Fatal(err, n, conn)
	}
	entry := db.automaticStatement(ctx, "select ?", []any{1})
	if entry == nil {
		t.Fatal("expected warm entry")
	}
	mysqlStatements.expire(time.Now().Add(time.Hour))
	if conn.closes != 1 {
		t.Fatal("closed in use")
	}
	mysqlStatements.release(entry, false)
	rows, err := db.modelRows(ctx, "select ?", 7)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	mysqlStatements.expire(time.Now().Add(time.Hour))
	if !rows.Next() || rows.Scan(&n) != nil || n != 7 {
		t.Fatal(rows.Err(), n)
	}
	if err := rows.Close(); err != nil || conn.closes != 2 {
		t.Fatal(err, conn)
	}
}

// TestAutomaticReadIsolation checks that explicit scopes and excluded reads never enter probation.
func TestAutomaticReadIsolation(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	db := Open(pool, Config{Dialect: MySQL})
	explicit, closeCache := db.WithStatementCache(1)
	defer closeCache()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for range 3 {
		for _, other := range []DB{db.WithoutAutomaticStatementReuse(), explicit, db.BindTx(new(sql.Tx)), Open(pool, Config{Dialect: Postgres}), Open(pool, Config{Dialect: SQLite})} {
			if other.automaticStatement(t.Context(), "select ?", []any{1}) != nil {
				t.Fatal("crossed session boundary")
			}
		}
		if db.automaticStatement(t.Context(), "select 1", nil) != nil || db.automaticStatement(canceled, "select ?", []any{1}) != nil || db.automaticStatement(t.Context(), strings.Repeat("a", maxReadBytes+1), []any{1}) != nil {
			t.Fatal("ineligible query")
		}
	}
}

// TestAutomaticReadConcurrency exercises cursor creation during expiry with one available connection.
func TestAutomaticReadConcurrency(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			for j := range 50 {
				if i == 0 {
					mysqlStatements.expire(time.Now().Add(time.Hour))
					continue
				}
				var got int
				want := 100*i + j
				if err := db.scanRow(ctx, "select ?", []any{want}, &got); err != nil || got != want {
					t.Error(err, got, want)
					return
				}
			}
		})
	}
	wg.Wait()
}

// TestReadCacheTimer verifies that an active borrower survives a sweep and the timer stops after cleanup.
func TestReadCacheTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &cacheConn{}
		pool := sql.OpenDB(batchConnector{conn: conn})
		defer pool.Close()
		c := readCache{items: make(map[readKey]*readStatement), counts: make(map[*sql.DB]int), seed: maphash.MakeSeed()}
		c.acquire(t.Context(), pool, "select ?")
		entry := c.acquire(t.Context(), pool, "select ?")
		time.Sleep(2 * readIdle)
		synctest.Wait()
		if !c.scheduled || conn.closes != 0 {
			t.Fatal("active statement expired")
		}
		c.release(entry, false)
		time.Sleep(2 * readIdle)
		synctest.Wait()
		if c.scheduled || len(c.items) != 0 || len(c.counts) != 0 || conn.closes != 1 {
			t.Fatal("idle statement retained")
		}
	})
}

// TestReadCacheReservation ensures a blocked prepare cannot stall another query or leak capacity.
func TestReadCacheReservation(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	c := readCache{items: make(map[readKey]*readStatement), counts: make(map[*sql.DB]int), seed: maphash.MakeSeed()}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c.acquire(ctx, pool, "select ?")
	wait, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan *readStatement, 1)
	go func() { done <- c.acquire(wait, pool, "select ?") }()
	for pool.Stats().WaitCount == 0 {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	if c.acquire(ctx, pool, "select ?") != nil {
		t.Fatal("duplicate prepare")
	}
	stop()
	if <-done != nil || len(c.items) != 0 || len(c.counts) != 0 {
		t.Fatal("cancelled prepare retained")
	}
}

// TestReadCachePreparePanic protects the shared budget even when a driver panics.
func TestReadCachePreparePanic(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	c := readCache{items: make(map[readKey]*readStatement), counts: make(map[*sql.DB]int), seed: maphash.MakeSeed()}
	c.acquire(t.Context(), pool, "panic")
	defer func() {
		if recover() != "prepare" || len(c.items) != 0 || len(c.counts) != 0 {
			t.Fatal("prepare panic lost or reservation retained")
		}
	}()
	c.acquire(t.Context(), pool, "panic")
}

// TestReadCacheDrain waits for other users before closing a failed statement.
func TestReadCacheDrain(t *testing.T) {
	conn := &readProbe{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: MySQL})
	ctx := t.Context()
	const query = "select ? as value"
	var result int
	if err := db.scanRow(ctx, query, []any{1}, &result); err != nil {
		t.Fatal(err)
	}
	hold := db.automaticStatement(ctx, query, []any{2})
	if hold == nil {
		t.Fatal("missing statement")
	}
	if err := db.scanRow(ctx, query, []any{nil}, &result); err != sql.ErrNoRows {
		t.Fatal(err)
	}
	conn.fail = true
	if err := db.scanRow(ctx, query, []any{3}, &result); err != io.ErrUnexpectedEOF || conn.executions != 2 || conn.direct != 1 {
		t.Fatal(err, conn)
	}
	if err := db.scanRow(ctx, query, []any{4}, &result); err != nil || result != 4 || conn.direct != 2 || conn.closes != 0 {
		t.Fatal(err, conn)
	}
	mysqlStatements.release(hold, false)
	if conn.closes != 1 {
		t.Fatal("failed statement retained")
	}
}

// TestDirectReads keeps the driver's behavior on one session even when another has a warm statement.
func TestDirectReads(t *testing.T) {
	conn := &readProbe{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	direct := db.WithoutAutomaticStatementReuse()
	var result int
	for i, session := range []DB{db, db, direct, direct, db} {
		if err := session.scanRow(t.Context(), "select ? as id", []any{i}, &result); err != nil || result != i {
			t.Fatal(result, err)
		}
	}
	if conn.direct != 3 || conn.prepares != 1 || conn.executions != 2 {
		t.Fatal(conn)
	}
}

// TestAutomaticDeletes checks admission and opt-out through the public mutation path.
func TestAutomaticDeletes(t *testing.T) {
	conn := &cacheConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	m := Model[int]{Name: "items", Columns: []string{"id"}}
	for i, session := range []DB{db, db, db, db.WithoutAutomaticStatementReuse()} {
		n, err := m.Query(session).Where("id = ?", i+1).Delete(t.Context())
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	if conn.direct != 2 || conn.prepares != 1 || conn.executions != 2 {
		t.Fatal(conn)
	}
}

// failedChangeConn simulates losing the response after the server accepts a write.
type failedChangeConn struct{ cacheConn }

// Prepare allows the first direct call to succeed before a prepared execution fails.
func (c *failedChangeConn) Prepare(string) (driver.Stmt, error) {
	c.prepares++
	return &failedChangeStmt{cacheStmt{conn: &c.cacheConn}}, nil
}

// failedChangeStmt distinguishes an ambiguous write failure from a prepare error.
type failedChangeStmt struct{ cacheStmt }

// Exec records the attempt so the test can detect a replay.
func (s *failedChangeStmt) Exec([]driver.Value) (driver.Result, error) {
	s.conn.executions++
	return nil, io.ErrUnexpectedEOF
}

// TestAutomaticChangeFailure guards against applying a mutation twice on failure.
func TestAutomaticChangeFailure(t *testing.T) {
	conn := &failedChangeConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	const query = "update items set count = count + 1 where id = ?"
	if _, err := db.executeChange(t.Context(), query, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.executeChange(t.Context(), query, 2); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if conn.direct != 1 || conn.executions != 1 || conn.closes != 1 {
		t.Fatal(conn)
	}
}
