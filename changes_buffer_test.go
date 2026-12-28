package orm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
)

// multiAssignmentConn checks that pooled writes keep their values and keys together.
type multiAssignmentConn struct{ driver.Conn }

// Close permits the pool to release its test connection.
func (*multiAssignmentConn) Close() error { return nil }

// ExecContext validates each concurrent write before its private buffer is released.
func (*multiAssignmentConn) ExecContext(ctx context.Context, _ string, args []driver.NamedValue) (driver.Result, error) {
	id := int64(ctx.Value(mutationScopeKey{}).(int))
	if len(args) != 3 || args[0].Value != id || args[1].Value != id || args[2].Value != id {
		return nil, errors.New("mismatched multi-column bindings")
	}
	return driver.RowsAffected(1), nil
}

// TestChangesBufferLifetime checks concurrent execution and retained log arguments.
func TestChangesBufferLifetime(t *testing.T) {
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
	pool := sql.OpenDB(batchConnector{conn: &multiAssignmentConn{}})
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	db := Open(pool, Config{Dialect: Postgres, Logger: logger})
	model := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := model.PrepareQuery[int, planQuery](nil)
	a, b := BindColumn[int, int](&model, 1), BindColumn[int, int](&model, 2)
	var workers sync.WaitGroup
	for id := 1; id <= 64; id++ {
		workers.Go(func() {
			ctx := context.WithValue(t.Context(), mutationScopeKey{}, id)
			change := Changes(a.Set(id), b.Set(id))
			for range 2 {
				if n, err := start(db).WhereID(id).Update(ctx, change); err != nil || n != 1 {
					t.Error(n, err)
				}
			}
		})
	}
	workers.Wait()
	if len(records) != 128 {
		t.Fatal("missing log records", len(records))
	}
	seen := make(map[int]int)
	for _, args := range records {
		if len(args) != 3 || args[0] != args[1] || args[1] != args[2] {
			t.Fatal("logged bindings changed", args)
		}
		id, ok := args[0].(int)
		if !ok || id < 1 || id > 64 {
			t.Fatal("unexpected logged key", args)
		}
		seen[id]++
	}
	for id := 1; id <= 64; id++ {
		if seen[id] != 2 {
			t.Fatal("lost logged update", id, seen[id])
		}
	}
}

// TestChangesBufferBounds covers pooled widths, heap fallback and filter growth.
func TestChangesBufferBounds(t *testing.T) {
	for _, sample := range []struct{ width, filters int }{{1, 0}, {8, 0}, {9, 0}, {8, 20}} {
		t.Run(fmt.Sprintf("%d/%d", sample.width, sample.filters), func(t *testing.T) {
			width := sample.width
			model := Model[int]{Name: "items", Columns: []string{"id"}}
			for i := range width {
				model.Columns = append(model.Columns, fmt.Sprintf("a%d", i))
			}
			fields := make([]Assignment[int], width)
			for i := range fields {
				fields[i] = BindColumn[int, int](&model, i+1).Set(i + 10)
			}
			change := Changes(fields...)
			conn := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			t.Cleanup(func() { pool.Close() })
			q := model.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
			for i := range sample.filters {
				q = q.Where("id <> ?", i+100)
			}
			for range 2 {
				if n, err := q.Update(t.Context(), change); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				if len(conn.args) != width+1+sample.filters {
					t.Fatal(conn.args)
				}
				for i := range width {
					if conn.args[i].Value != int64(i+10) {
						t.Fatal("assignment changed", i, conn.args)
					}
				}
				if conn.args[width].Value != int64(7) {
					t.Fatal("filter changed", conn.args)
				}
				for i := range sample.filters {
					if conn.args[width+1+i].Value != int64(i+100) {
						t.Fatal("additional filter changed", conn.args)
					}
				}
			}
		})
	}
}

// TestChangesBufferRejected keeps malformed changes out of the driver on both paths.
func TestChangesBufferRejected(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	other := model
	a := BindColumn[int, int](&model, 1)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	t.Cleanup(func() { pool.Close() })
	q := model.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	for _, change := range []Change[int]{
		Changes[int](),
		Changes(a.Set(2), a.Set(3)),
		Changes(a.Set(2), BindColumn[int, int](&other, 2).Set(3)),
		Changes(a.Set(2), BindColumn[int, int](&model, 0).Set(3)),
	} {
		if _, err := q.Update(t.Context(), change); err == nil || conn.query != "" {
			t.Fatal("invalid change reached the driver", conn.query, err)
		}
	}
	if n, err := q.Update(t.Context(), Changes(a.Set(2), BindColumn[int, int](&model, 2).Set(3))); err != nil || n != 1 {
		t.Fatal("rejected change poisoned pooled storage", n, err)
	}
}
