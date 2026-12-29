package pgx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// TestCountFallbackRetry limits retries to failures before rows are returned.
func TestCountFallbackRetry(t *testing.T) {
	executionErr := errors.New("execution failed")
	acquisitionErr := errors.New("connection acquisition failed")
	for _, test := range []struct {
		name        string
		failures    int
		queryErr    error
		nextErr     error
		value       driver.Value
		connectErr  error
		cancel      bool
		wantErr     error
		wantMessage string
		connections int
		queries     int
	}{
		{name: "bad connection before execution", failures: 1, queryErr: driver.ErrBadConn, value: int64(7), connections: 2, queries: 2},
		{name: "bad connections stop after the pool's retries", failures: 4, queryErr: driver.ErrBadConn, wantErr: driver.ErrBadConn, connections: 4, queries: 4},
		{name: "execution error is not replayed", failures: 1, queryErr: executionErr, wantErr: executionErr, connections: 1, queries: 1},
		{name: "bad connection from rows during scan is not replayed", nextErr: driver.ErrBadConn, wantErr: driver.ErrBadConn, connections: 1, queries: 1},
		{name: "scan conversion error is not replayed", value: "not an integer", wantMessage: "converting driver.Value", connections: 1, queries: 1},
		{name: "canceled context", cancel: true, wantErr: context.Canceled},
		{name: "acquisition failure", connectErr: acquisitionErr, wantErr: acquisitionErr, connections: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := &retryState{t: t, failures: test.failures, queryErr: test.queryErr, nextErr: test.nextErr, value: test.value, connectErr: test.connectErr}
			pool := sql.OpenDB(&retryConnector{state: state})
			defer pool.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.cancel {
				cancel()
			}
			n, err := count(ctx, pool, "SELECT count(*) FROM items WHERE active = $1", true)
			if test.wantMessage != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantMessage) {
					t.Fatalf("count error = %v, want %q", err, test.wantMessage)
				}
			} else if !errors.Is(err, test.wantErr) {
				t.Fatalf("count error = %v, want %v", err, test.wantErr)
			}
			if err == nil && n != 7 {
				t.Errorf("count = %d, want 7", n)
			}
			if err != nil && n != 0 {
				t.Errorf("count after error = %d, want 0", n)
			}
			if state.connections != test.connections || len(state.queried) != test.queries {
				t.Fatalf("connections/queries = %d/%d, want %d/%d", state.connections, len(state.queried), test.connections, test.queries)
			}
			for i, connection := range state.queried {
				if connection != i+1 {
					t.Errorf("query %d used connection %d, want %d", i+1, connection, i+1)
				}
			}
		})
	}
}

// TestCountStalePool ensures the final attempt can bypass remaining idle
// connections even if they all pass checkout and fail before sending SQL.
func TestCountStalePool(t *testing.T) {
	state := &retryState{t: t, failures: 3, queryErr: driver.ErrBadConn, value: int64(7)}
	pool := sql.OpenDB(&retryConnector{state: state})
	defer pool.Close()
	var idle [5]*sql.Conn
	pool.SetMaxIdleConns(len(idle))
	for i := range idle {
		conn, err := pool.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		idle[i] = conn
	}
	for _, conn := range idle {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	n, err := count(t.Context(), pool, "SELECT count(*) FROM items WHERE active = $1", true)
	if err != nil || n != 7 || len(state.queried) != 4 || state.queried[3] != len(idle)+1 {
		t.Fatalf("count = %d, err = %v, connections queried = %v, want recovery on a fresh connection", n, err, state.queried)
	}
}

// retryState records physical connections so a retry cannot reuse a failed one.
type retryState struct {
	t           *testing.T
	failures    int
	queryErr    error
	nextErr     error
	value       driver.Value
	connectErr  error
	connections int
	queried     []int
}

// retryConnector supplies wrapped connections without registering a global driver.
type retryConnector struct {
	state *retryState
}

// Connect assigns each physical connection a distinct identity.
func (c *retryConnector) Connect(context.Context) (driver.Conn, error) {
	c.state.connections++
	if c.state.connectErr != nil {
		return nil, c.state.connectErr
	}
	return &retryConn{Conn: &retryBaseConn{}, state: c.state, id: c.state.connections}, nil
}

// Driver satisfies the connector contract without permitting implicit opens.
func (c *retryConnector) Driver() driver.Driver { return retryDriver{} }

// retryDriver rejects unexpected use of the legacy driver path.
type retryDriver struct{}

// Open rejects calls because these tests use a connector.
func (retryDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unexpected driver.Open")
}

// retryBaseConn supplies the database/sql connection contract beneath the wrapper.
type retryBaseConn struct{}

// Prepare rejects statements because the fallback must use QueryContext.
func (*retryBaseConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected Prepare")
}

// Close releases the fake connection without external resources.
func (*retryBaseConn) Close() error { return nil }

// Begin rejects transactions because count does not need one.
func (*retryBaseConn) Begin() (driver.Tx, error) { return nil, errors.New("unexpected Begin") }

// retryConn hides the native connection type to force the SQL fallback.
type retryConn struct {
	driver.Conn
	state *retryState
	id    int
}

// QueryContext verifies fallback binding and injects failures before returning rows.
func (c *retryConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.state.t.Helper()
	if query != "SELECT count(*) FROM items WHERE active = $1" || len(args) != 1 || args[0].Ordinal != 1 || args[0].Value != true {
		c.state.t.Fatalf("unexpected query/binding: %q, %v", query, args)
	}
	c.state.queried = append(c.state.queried, c.id)
	if len(c.state.queried) <= c.state.failures {
		return nil, c.state.queryErr
	}
	return &retryRows{value: c.state.value, err: c.state.nextErr}, nil
}

// retryRows separates execution failures from errors surfaced by Scan.
type retryRows struct {
	value driver.Value
	err   error
	done  bool
}

// Columns supplies the single count result column.
func (*retryRows) Columns() []string { return []string{"count"} }

// Close releases rows without external resources.
func (*retryRows) Close() error { return nil }

// Next returns at most one result so QueryRow follows its ordinary scan path.
func (r *retryRows) Next(dest []driver.Value) error {
	if r.err != nil {
		return r.err
	}
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.value
	return nil
}
