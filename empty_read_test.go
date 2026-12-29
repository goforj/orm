package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
)

// emptyReadConn exposes cursor failures without requiring a database service.
type emptyReadConn struct {
	cacheConn
	count, closes               int
	name                        driver.Value
	queryErr, nextErr, closeErr error
}

// QueryContext gives each execution a fresh cursor over the configured result.
func (c *emptyReadConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if c.queryErr != nil {
		return nil, c.queryErr
	}
	return &emptyReadRows{conn: c, remaining: c.count}, nil
}

// emptyReadRows preserves terminal cursor errors and explicit closure.
type emptyReadRows struct {
	conn      *emptyReadConn
	remaining int
}

// Columns matches the existing relationship fixture mapping.
func (*emptyReadRows) Columns() []string { return []string{"id", "name"} }

// Close records whether empty and populated reads release their cursor.
func (r *emptyReadRows) Close() error { r.conn.closes++; return r.conn.closeErr }

// Next returns configured rows before the terminal error.
func (r *emptyReadRows) Next(dest []driver.Value) error {
	if r.remaining == 0 {
		if r.conn.nextErr != nil {
			return r.conn.nextErr
		}
		return io.EOF
	}
	r.remaining--
	dest[0], dest[1] = int64(r.remaining+1), "target"
	if r.conn.name != nil {
		dest[1] = r.conn.name
	}
	return nil
}

// TestEmptyReadBuffers preserves callbacks, errors and nonnil empty list results.
func TestEmptyReadBuffers(t *testing.T) {
	for _, mode := range []string{"list", "hinted", "limited", "zeroLimit", "emptyPage", "zeroWindow"} {
		t.Run(mode, func(t *testing.T) {
			conn := &emptyReadConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			after, policy, bound := 0, 0, 0
			db := Open(pool, Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) {
				policy++
				return []Constraint{{Column: "id", Value: int64(9)}}, nil
			}, Hooks: Hooks{After: func(_ context.Context, _ DB, e Event) error {
				after++
				if e.Rows != 0 {
					t.Fatal(e)
				}
				return nil
			}}})
			m := Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(*relatedKeyChild, []any) { bound++ }}
			q := m.Query(db)
			var window *readWindow[relatedKeyChild]
			switch mode {
			case "hinted":
				q.hint = 1000
			case "limited":
				q = q.Limit(128)
			case "zeroLimit":
				q = q.Limit(0)
			case "emptyPage":
				q = q.Limit(9)
				window = &readWindow[relatedKeyChild]{detectMore: true}
			case "zeroWindow":
				q = q.Limit(1)
				window = &readWindow[relatedKeyChild]{detectMore: true}
				conn.count = 1
			}
			rows, err := readModels(t.Context(), q, window)
			if err != nil || rows == nil || len(rows) != 0 || cap(rows) != 0 {
				t.Fatal(rows, cap(rows), err)
			}
			if bound != 0 || after != 1 || policy != 1 || conn.closes != 1 {
				t.Fatal(bound, after, policy, conn.closes)
			}
			if window != nil && window.more != (mode == "zeroWindow") {
				t.Fatal(window.more)
			}
		})
	}
}

// TestEmptyReadFailures keeps cursor and callback failures observable without partial results.
func TestEmptyReadFailures(t *testing.T) {
	failure := errors.New("read failure")
	for _, mode := range []string{"query", "next", "nextAfterRow", "close", "after", "cancel", "scan"} {
		t.Run(mode, func(t *testing.T) {
			conn := &emptyReadConn{}
			switch mode {
			case "query":
				conn.queryErr = failure
			case "next":
				conn.nextErr = failure
			case "nextAfterRow":
				conn.nextErr = failure
				conn.count = 1
			case "scan":
				conn.count = 1
			case "close":
				conn.closeErr = failure
			}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			db := Open(pool, Config{Dialect: Postgres, Hooks: Hooks{After: func(context.Context, DB, Event) error {
				if mode == "after" {
					return failure
				}
				return nil
			}}})
			m := Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(row *relatedKeyChild, dest []any) {
				dest[0], dest[1] = &row.ID, &row.Name
				if mode == "scan" {
					dest[1] = &emptyReadReject{err: failure}
				}
			}}
			ctx := t.Context()
			want := failure
			if mode == "cancel" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			}
			q := m.Query(db)
			q.hint = 1000
			rows, err := q.All(ctx)
			if !errors.Is(err, want) || rows != nil {
				t.Fatal(rows, err)
			}
		})
	}
}

// TestReadBufferFirstOwnership preserves independent retained model bindings and empty First errors.
func TestReadBufferFirstOwnership(t *testing.T) {
	conn := &emptyReadConn{count: 1}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: Postgres})
	var retained []*relatedKeyChild
	m := Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(row *relatedKeyChild, dest []any) {
		retained = append(retained, row)
		dest[0], dest[1] = &row.ID, &row.Name
	}}
	for range 2 {
		row, err := m.Query(db).First(t.Context())
		if err != nil || row.ID != 1 {
			t.Fatal(row, err)
		}
	}
	if len(retained) != 2 || retained[0] == retained[1] {
		t.Fatal("First shared model buffers")
	}
	retained[1].ID = 42
	if retained[0].ID != 1 {
		t.Fatal(retained)
	}
	conn.count = 0
	if _, err := m.Query(db).First(t.Context()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if len(retained) != 2 {
		t.Fatal("empty First invoked binding")
	}
}

// TestReadBufferProjectionAndStorage keeps decoding and per-row callback destinations intact.
func TestReadBufferProjectionAndStorage(t *testing.T) {
	conn := &emptyReadConn{count: 3, name: `"decoded"`}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: Postgres})
	m := Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Storage: map[string]FieldStorage{"name": FieldStorage{}.JSON()}, Bind: func(row *relatedKeyChild, dest []any) { dest[0], dest[1] = &row.ID, &row.Name }}
	var pointers []*relatedKeyChild
	rows, err := Project(t.Context(), m.Query(db), m.Columns, func(row *relatedKeyChild, dest []any) {
		pointers = append(pointers, row)
		dest[0], dest[1] = &row.ID, &row.Name
	})
	if err != nil || len(rows) != 3 || len(pointers) != 3 {
		t.Fatal(rows, err)
	}
	for i, row := range rows {
		if row.ID != int64(3-i) || row.Name != "decoded" {
			t.Fatal(rows)
		}
	}
	for i := range pointers {
		for j := 0; j < i; j++ {
			if pointers[i] == pointers[j] {
				t.Fatal("projection reused a row")
			}
		}
	}
	q := m.Query(db).Limit(3)
	advances := 0
	page := readWindow[relatedKeyChild]{detectMore: true, advance: func(row *relatedKeyChild) error {
		advances++
		if row.ID != 2 {
			t.Fatal(row)
		}
		return nil
	}}
	rows, err = readModels(t.Context(), q, &page)
	if err != nil || len(rows) != 2 || !page.more || advances != 1 {
		t.Fatal(rows, page.more, advances, err)
	}
}

// emptyReadReject exposes a deterministic scan failure.
type emptyReadReject struct{ err error }

// Scan preserves the original error for the caller.
func (v *emptyReadReject) Scan(any) error { return v.err }

// TestEmptyReadRelationship clears stale children when a hinted target read has no matches.
func TestEmptyReadRelationship(t *testing.T) {
	parents, model, path, conn, pool, db := relatedKeyFixture(256, 256)
	defer pool.Close()
	conn.targets = 0
	for i := range parents {
		parents[i].Children = []relatedKeyChild{{ID: -1}}
	}
	if err := path.attach(t.Context(), db, model, parents); err != nil {
		t.Fatal(err)
	}
	for _, parent := range parents {
		if len(parent.Children) != 0 {
			t.Fatal(parent)
		}
	}
}

// TestPageAfterCloseFailure keeps the partial page private when the lookahead row triggers a failed close.
func TestPageAfterCloseFailure(t *testing.T) {
	failure := errors.New("closing page")
	conn := &emptyReadConn{count: 2, closeErr: failure}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	m := Model[relatedKeyChild]{Name: "targets", Columns: []string{"id", "name"}, Bind: func(row *relatedKeyChild, dest []any) {
		dest[0], dest[1] = &row.ID, &row.Name
	}}
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Limit(1)
	rows, more, err := q.PageAfter(t.Context(), nil)
	if !errors.Is(err, failure) || rows != nil || more || conn.closes != 1 || pool.Stats().InUse != 0 {
		t.Fatal(err, rows, more, conn.closes, pool.Stats())
	}
	conn.closeErr = nil
	rows, more, err = q.PageAfter(t.Context(), nil)
	if err != nil || len(rows) != 1 || !more || conn.closes != 2 {
		t.Fatal(err, rows, more, conn.closes)
	}
}
