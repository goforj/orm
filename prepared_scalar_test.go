package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

// preparedScalarConn tracks attempts separately from opened and released cursors.
type preparedScalarConn struct {
	cacheConn
	mode          string
	cursors, next int
}

// Prepare keeps a single physical connection throughout each comparison.
func (c *preparedScalarConn) Prepare(string) (driver.Stmt, error) {
	c.prepares++
	return &preparedScalarStmt{cacheStmt{conn: &c.cacheConn}, c}, nil
}

// preparedScalarStmt allows failures before or after the driver returns a cursor.
type preparedScalarStmt struct {
	cacheStmt
	owner *preparedScalarConn
}

// Query makes an unintended retry or missing close observable.
func (s *preparedScalarStmt) Query([]driver.Value) (driver.Rows, error) {
	c := s.owner
	c.executions++
	switch c.mode {
	case "query":
		return nil, io.ErrUnexpectedEOF
	case "column", "column-error":
		return &preparedColumnRows{preparedScalarRows{c}}, nil
	}
	return &preparedScalarRows{c}, nil
}

// preparedScalarRows leaves a second result available to detect excess reads.
type preparedScalarRows struct{ owner *preparedScalarConn }

// Columns includes a multi-column fallback with the same first destination.
func (r *preparedScalarRows) Columns() []string {
	if r.owner.mode == "multiple" {
		return []string{"id", "name"}
	}
	return []string{"id"}
}

// Close models a late server error after exhaustion or a successful scan.
func (r *preparedScalarRows) Close() error {
	r.owner.cursors++
	switch r.owner.mode {
	case "close", "empty-close", "conversion-close", "next-close":
		return io.ErrClosedPipe
	}
	return nil
}

// Next distinguishes iteration errors from conversion errors.
func (r *preparedScalarRows) Next(dest []driver.Value) error {
	c := r.owner
	c.next++
	switch c.mode {
	case "next", "next-close", "raw-next":
		return io.ErrUnexpectedEOF
	case "empty", "empty-close":
		return io.EOF
	}
	if c.next > 2 {
		return io.EOF
	}
	dest[0] = int64(41 + c.next)
	switch c.mode {
	case "conversion", "conversion-close":
		dest[0] = "invalid integer"
	case "multiple":
		dest[1] = "second"
	}
	return nil
}

// preparedColumnRows exercises drivers that scan directly into the caller's destination.
type preparedColumnRows struct{ preparedScalarRows }

// NextRow provides one columnar result, independent of the legacy Next method.
func (r *preparedColumnRows) NextRow() error {
	r.owner.next++
	if r.owner.next > 1 {
		return io.EOF
	}
	return nil
}

// ScanColumn rejects a wrapper that would change the destination type observed by drivers.
func (r *preparedColumnRows) ScanColumn(ctx driver.ScanContext, index int, dst any) error {
	if _, ok := dst.(*int64); !ok || index != 0 {
		return errors.New("unexpected column destination")
	}
	if r.owner.mode == "column-error" {
		return io.ErrUnexpectedEOF
	}
	return sql.ConvertAssign(ctx, dst, []byte("52"))
}

// scalarOutcome includes the assigned value because Close may fail after a successful scan.
type scalarOutcome struct {
	n         int64
	text, err string
	next      int
}

// scalarScan runs one arm with a fresh connection so cursor state cannot cross comparisons.
func scalarScan(t *testing.T, mode string, candidate bool) scalarOutcome {
	t.Helper()
	c := &preparedScalarConn{mode: mode}
	pool := sql.OpenDB(batchConnector{conn: c})
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	stmt, err := pool.PrepareContext(t.Context(), "SELECT ?")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	out := scalarOutcome{n: 19}
	dest := []any{&out.n}
	var raw sql.RawBytes
	switch mode {
	case "cancel":
		cancel()
	case "raw", "raw-next":
		dest = []any{&raw}
	case "nil":
		dest = []any{nil}
	case "typed-nil":
		dest = []any{(*int64)(nil)}
	case "none":
		dest = nil
	case "multiple", "too-many":
		dest = []any{&out.n, &out.text}
	}
	if candidate {
		err = scanPreparedRow(ctx, stmt, []any{7}, dest...)
	} else {
		err = stmt.QueryRowContext(ctx, 7).Scan(dest...)
	}
	queries, closes := 1, 1
	switch mode {
	case "cancel":
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		queries, closes = 0, 0
	case "query":
		closes = 0
	case "empty":
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	case "close":
		if !errors.Is(err, io.ErrClosedPipe) || out.n != 42 {
			t.Fatal(err, out.n)
		}
	case "column":
		if err != nil || out.n != 52 {
			t.Fatal(err, out.n)
		}
	}
	if c.executions != queries || c.cursors != closes || c.prepares != 1 || pool.Stats().InUse != 0 {
		t.Fatal(c.executions, c.cursors, c.prepares, pool.Stats())
	}
	out.err, out.next = fmt.Sprint(err), c.next
	return out
}

// TestPreparedScalarParity keeps error precedence and destination ownership aligned with database/sql.
func TestPreparedScalarParity(t *testing.T) {
	for _, mode := range []string{"success", "empty", "query", "next", "conversion", "cancel", "close", "empty-close", "conversion-close", "next-close", "raw", "raw-next", "nil", "typed-nil", "none", "multiple", "too-many", "column", "column-error"} {
		t.Run(mode, func(t *testing.T) {
			want, got := scalarScan(t, mode, false), scalarScan(t, mode, true)
			if got != want {
				t.Fatal("candidate", got, "standard", want)
			}
			if mode == "success" && (got.n != 42 || got.next != 1 || got.err != "<nil>") {
				t.Fatal(got)
			}
		})
	}
}

// TestPreparedScalarLifecycle verifies that callbacks observe a released cursor, even when they panic.
func TestPreparedScalarLifecycle(t *testing.T) {
	for _, mode := range []string{"automatic", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			conn := &readProbe{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			defer mysqlStatements.expire(time.Now().Add(time.Hour))
			pool.SetMaxOpenConns(1)
			calls := 0
			model := Model[int]{Name: "items", Columns: []string{"id"}}
			key := BindColumn[int, int64](&model, 0)
			db := Open(pool, Config{Dialect: MySQL, Hooks: Hooks{Observe: func(event Event, _ time.Duration, err error) {
				calls++
				if pool.Stats().InUse != 0 || err != nil || event.Rows != int64(calls) {
					t.Fatal(calls, err, event, pool.Stats())
				}
				if calls == 3 {
					panic("observer")
				}
			}}})
			run := func(db DB) error {
				for id := int64(1); id <= 4; id++ {
					func() {
						if id == 3 {
							defer func() {
								if recover() != "observer" {
									t.Fatal("missing observer panic")
								}
							}()
						}
						n, err := model.Query(db).Filter(key.Eq(id)).Count(t.Context())
						if err != nil || n != id {
							t.Fatal(n, id, err)
						}
					}()
				}
				return nil
			}
			if mode == "explicit" {
				if err := db.Prepared(1, run); err != nil {
					t.Fatal(err)
				}
			} else if err := run(db); err != nil {
				t.Fatal(err)
			}
			if calls != 4 || conn.prepares != 1 || conn.executions+conn.direct != 4 || conn.executions < 3 {
				t.Fatal(calls, conn.prepares, conn.executions, conn.direct)
			}
		})
	}
}

// BenchmarkPreparedCount measures binding and scanning on a reused statement without server latency.
func BenchmarkPreparedCount(b *testing.B) {
	conn := &readProbe{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	model := Model[int]{Name: "items", Columns: []string{"id"}}
	key := BindColumn[int, int64](&model, 0)
	var id int64
	b.ReportAllocs()
	for b.Loop() {
		id = id%1000 + 1
		count, err := model.Query(db).Filter(key.Eq(id)).Count(b.Context())
		if err != nil || count != id {
			b.Fatal(count, id, err)
		}
	}
}
