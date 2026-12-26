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
			c.release(entry)
			hit := c.acquire(t.Context(), pool, name)
			if hit != entry {
				t.Fatal("failed to reuse")
			}
			c.release(hit)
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
	defer mysqlReads.expire(time.Now().Add(time.Hour))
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
	entry := db.automaticRead(ctx, "select ?", []any{1})
	if entry == nil {
		t.Fatal("expected warm entry")
	}
	mysqlReads.expire(time.Now().Add(time.Hour))
	if conn.closes != 0 {
		t.Fatal("closed in use")
	}
	mysqlReads.release(entry)
	rows, err := db.modelRows(ctx, "select ?", 7)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	mysqlReads.expire(time.Now().Add(time.Hour))
	if !rows.Next() || rows.Scan(&n) != nil || n != 7 {
		t.Fatal(rows.Err(), n)
	}
	if err := rows.Close(); err != nil || conn.closes != 1 {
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
		for _, other := range []DB{explicit, db.BindTx(new(sql.Tx)), Open(pool, Config{Dialect: Postgres}), Open(pool, Config{Dialect: SQLite})} {
			if other.automaticRead(t.Context(), "select ?", []any{1}) != nil {
				t.Fatal("crossed session boundary")
			}
		}
		if db.automaticRead(t.Context(), "select 1", nil) != nil || db.automaticRead(canceled, "select ?", []any{1}) != nil || db.automaticRead(t.Context(), strings.Repeat("a", maxReadBytes+1), []any{1}) != nil {
			t.Fatal("ineligible query")
		}
	}
}

// TestAutomaticReadConcurrency exercises cursor creation during expiry with one available connection.
func TestAutomaticReadConcurrency(t *testing.T) {
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	defer mysqlReads.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			for j := range 50 {
				if i == 0 {
					mysqlReads.expire(time.Now().Add(time.Hour))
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
