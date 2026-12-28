package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// assignmentConn verifies that every execution sees the value captured for its own key.
type assignmentConn struct {
	cacheConn
}

// ExecContext exercises direct execution before the automatic statement cache admits a write.
func (c *assignmentConn) ExecContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Result, error) {
	c.direct++
	if len(args) != 2 || args[0].Value != args[1].Value {
		return nil, errors.New("mismatched direct bindings")
	}
	return driver.RowsAffected(1), nil
}

// Prepare keeps a driver statement alive across independently captured changes.
func (c *assignmentConn) Prepare(string) (driver.Stmt, error) {
	c.prepares++
	return &assignmentStmt{cacheStmt{conn: &c.cacheConn}}, nil
}

// assignmentStmt expects a replacement value followed by its key.
type assignmentStmt struct{ cacheStmt }

// NumInput lets database/sql reject a missing or duplicated argument.
func (*assignmentStmt) NumInput() int { return 2 }

// Exec rejects stale filter or assignment values on a warm plan.
func (s *assignmentStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.conn.executions++
	if args[0] != args[1] {
		return nil, errors.New("mismatched prepared bindings")
	}
	return driver.RowsAffected(1), nil
}

// TestAssignmentBufferLifetime checks retained log records after overlapping updates return their scratch storage.
func TestAssignmentBufferLifetime(t *testing.T) {
	var mu sync.Mutex
	var records [][]any
	handler := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == "args" {
			mu.Lock()
			records = append(records, attr.Value.Any().([]any))
			mu.Unlock()
		}
		return attr
	}})
	logger := NewLogger(slog.New(handler))
	logger.ShowArgs = true
	conn := &assignmentConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL, Logger: logger})
	model := Model[int]{Name: "items", Columns: []string{"id", "value"}}
	start := model.PrepareQuery[int, planQuery](nil)
	field := BindColumn[int, int](&model, 1)
	const calls = 64
	var workers sync.WaitGroup
	for id := 1; id <= calls; id++ {
		workers.Go(func() {
			q := start(db).WhereID(id)
			if n, err := q.Update(t.Context(), field.Set(id)); err != nil || n != 1 {
				t.Errorf("update %d: %d rows, %v", id, n, err)
			}
		})
	}
	workers.Wait()
	if conn.executions == 0 || conn.executions+conn.direct != calls || len(records) != calls {
		t.Fatal(conn, len(records))
	}
	seen := make(map[int]bool)
	for _, args := range records {
		if len(args) != 2 || args[0] != args[1] {
			t.Fatal("logged bindings changed", args)
		}
		id, ok := args[0].(int)
		if !ok || id < 1 || id > calls || seen[id] {
			t.Fatal("invalid or duplicate update", args)
		}
		seen[id] = true
	}
}

// BenchmarkPreparedUpdate measures the typed key path including warm MySQL statement reuse.
func BenchmarkPreparedUpdate(b *testing.B) {
	conn := &assignmentConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	defer mysqlStatements.expire(time.Now().Add(time.Hour))
	db := Open(pool, Config{Dialect: MySQL})
	model := Model[int]{Name: "items", Columns: []string{"id", "value"}}
	start := model.PrepareQuery[int, planQuery](nil)
	field := BindColumn[int, int](&model, 1)
	for id := 1; id <= 3; id++ {
		if n, err := start(db).WhereID(id).Update(b.Context(), field.Set(id)); err != nil || n != 1 {
			b.Fatal(n, err)
		}
	}
	if conn.executions == 0 {
		b.Fatal("statement not prepared")
	}
	b.ReportAllocs()
	for id := 1000; b.Loop(); id++ {
		if n, err := start(db).WhereID(id).Update(b.Context(), field.Set(id)); err != nil || n != 1 {
			b.Fatal(n, err)
		}
	}
}

// TestAssignmentBufferRecovery keeps a saved change reusable across a rejected write and a panicking observer.
func TestAssignmentBufferRecovery(t *testing.T) {
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	reject := errors.New("policy unavailable")
	blocked, panicAfter := true, false
	db := Open(pool, Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) {
		if blocked {
			return nil, reject
		}
		return nil, nil
	}, Hooks: Hooks{Observe: func(_ Event, _ time.Duration, _ error) {
		if panicAfter {
			panic("observer")
		}
	}}})
	model := Model[int]{Name: "items", Columns: []string{"id", "value"}}
	start := model.PrepareQuery[int, planQuery](nil)
	field := BindColumn[int, int](&model, 1)
	change := field.Set(31)
	base := start(db).WhereID(7)
	if n, err := base.Update(t.Context(), change); n != 0 || !errors.Is(err, reject) || len(conn.args) != 0 {
		t.Fatal(n, err, conn.args)
	}
	blocked, panicAfter = false, true
	func() {
		defer func() {
			if got := recover(); got != "observer" {
				t.Fatalf("unexpected panic: %v", got)
			}
		}()
		_, _ = base.Update(t.Context(), change)
	}()
	saved := conn.args
	panicAfter = false
	if n, err := start(db).WhereID(8).Update(t.Context(), field.Set(42)); err != nil || n != 1 || len(conn.args) != 2 || conn.args[0].Value != int64(42) || conn.args[1].Value != int64(8) {
		t.Fatal(n, err, conn.args)
	}
	if n, err := base.Update(t.Context(), change); err != nil || n != 1 || len(conn.args) != 2 || conn.args[0].Value != int64(31) || conn.args[1].Value != int64(7) {
		t.Fatal(n, err, conn.args)
	}
	if len(saved) != 2 || saved[0].Value != int64(31) || saved[1].Value != int64(7) {
		t.Fatal("driver arguments changed", saved)
	}
}
