package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"goforj.dev/orm"
)

// dispatchConnector keeps each adapter on its own instrumented connection.
type dispatchConnector struct{ conn *dispatchConn }

// Driver lets database/sql identify the connector without global driver registration.
func (c dispatchConnector) Driver() driver.Driver { return c }

// Open returns the same connection as Connect for callers that inspect the driver.
func (c dispatchConnector) Open(string) (driver.Conn, error) { return c.conn, nil }

// Connect uses a single connection because the benchmark dispatches one call at a time.
func (c dispatchConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }

// dispatchConn records work reaching database/sql without simulating PostgreSQL execution.
type dispatchConn struct {
	calls int64
	last  string
}

// Close releases no external resources.
func (*dispatchConn) Close() error { return nil }

// Prepare rejects changes that would silently measure a different protocol.
func (*dispatchConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare in dispatch benchmark")
}

// Begin rejects an additional transaction wrapper around a single write.
func (*dispatchConn) Begin() (driver.Tx, error) {
	return nil, errors.New("unexpected transaction in dispatch benchmark")
}

// CheckNamedValue matches the pgx adapter, which defers argument conversion until encoding.
func (*dispatchConn) CheckNamedValue(*driver.NamedValue) error { return nil }

// QueryContext returns the same published post count to every adapter.
func (c *dispatchConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.last = query
	c.calls++
	return &countRows{}, nil
}

// ExecContext makes the adapter propagate one affected row for updates and deletes.
func (c *dispatchConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.last = query
	c.calls++
	return driver.RowsAffected(1), nil
}

// countRows models a single aggregate result for the normal scan path.
type countRows struct{ sent bool }

// Columns gives the aggregate a consistent name across adapters.
func (*countRows) Columns() []string { return []string{"count"} }

// Close needs no cleanup because the cursor owns no connection state.
func (*countRows) Close() error { return nil }

// Next supplies one integer and lets adapters check for further rows.
func (r *countRows) Next(dst []driver.Value) error {
	if r.sent {
		return io.EOF
	}
	dst[0], r.sent = int64(1000), true
	return nil
}

// dispatchClient selects the real PostgreSQL query builders but keeps the pool local.
func dispatchClient(t testing.TB, client string) (run, *dispatchConn) {
	prevEngine, prevPG, prevDialect, prevDriver := engine, pg, dialect, driverName
	t.Cleanup(func() { engine, pg, dialect, driverName = prevEngine, prevPG, prevDialect, prevDriver })
	engine, pg, dialect, driverName = "postgres", true, orm.Postgres, "pgx"
	c := &dispatchConn{}
	pool := sql.OpenDB(dispatchConnector{c})
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	fn, closeClient := openClient(client, pool)
	t.Cleanup(closeClient)
	return fn, c
}

// dispatchCases keeps the smoke test and benchmark on identical adapters and operations.
func dispatchCases(visit func(op, client string)) {
	for _, op := range []string{"count", "update", "delete"} {
		for _, client := range []string{"raw", "orm", "gorm", "laravel", "bun", "ent"} {
			visit(op, client)
		}
	}
}

// verify rejects missing statements and extra round trips outside the timer.
func (c *dispatchConn) verify(op string, n, sum int64) error {
	verb, want := strings.ToUpper(op), n
	if op == "count" {
		verb, want = "SELECT", 1000*n
	}
	if c.calls != n || sum != want || !strings.HasPrefix(strings.ToUpper(c.last), verb+" ") {
		return fmt.Errorf("%s got %d statements and sum %d, want %d and %d. Last SQL %q", op, c.calls, sum, n, want, c.last)
	}
	return nil
}

// TestPostgresDispatch checks all diagnostic paths without a server or speed threshold.
func TestPostgresDispatch(t *testing.T) {
	dispatchCases(func(op, client string) {
		t.Run(op+"/"+client, func(t *testing.T) {
			fn, c := dispatchClient(t, client)
			sum := fn(op, 1, false) + fn(op, 1000, false)
			if err := c.verify(op, 2, sum); err != nil {
				t.Fatal(err)
			}
		})
	})
}

// TestDispatchContract ensures unsupported work cannot look like a faster client.
func TestDispatchContract(t *testing.T) {
	c := &dispatchConn{calls: 1, last: "UPDATE posts SET category=$1 WHERE id=$2"}
	if _, err := c.Prepare(c.last); err == nil {
		t.Fatal("accepted a prepare")
	}
	if _, err := c.Begin(); err == nil {
		t.Fatal("accepted a transaction")
	}
	if c.verify("update", 2, 2) == nil || c.verify("update", 1, 0) == nil || c.verify("delete", 1, 1) == nil {
		t.Fatal("accepted a missing call, wrong result or wrong operation")
	}
	var checker driver.NamedValueChecker = c
	if err := checker.CheckNamedValue(&driver.NamedValue{Value: []int{1, 2}}); err != nil {
		t.Fatal(err)
	}
}

// BenchmarkPostgresDispatch separates query building and scanning from network and commit waits.
func BenchmarkPostgresDispatch(b *testing.B) {
	dispatchCases(func(op, client string) {
		b.Run(op+"/"+client, func(b *testing.B) {
			fn, c := dispatchClient(b, client)
			for i := int64(1); i <= 32; i++ {
				fn(op, i, i == 1)
			}
			c.calls = 0
			var id, sum int64
			b.ReportAllocs()
			for b.Loop() {
				id = id%1000 + 1
				sum += fn(op, id, false)
			}
			if err := c.verify(op, int64(b.N), sum); err != nil {
				b.Fatal(err)
			}
		})
	})
}
