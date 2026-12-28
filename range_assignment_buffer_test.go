package orm

import (
	"database/sql"
	"io"
	"log/slog"
	"reflect"
	"testing"
)

// TestRangeAssignmentBufferReuse preserves saved ranges, changes and logged operands across buffer reuse.
func TestRangeAssignmentBufferReuse(t *testing.T) {
	for _, dialect := range []Dialect{Postgres, SQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			var records [][]any
			handler := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
				if attr.Key == "args" {
					records = append(records, attr.Value.Any().([]any))
				}
				return attr
			}})
			logger := NewLogger(slog.New(handler))
			logger.ShowArgs = true
			conn := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			db := Open(pool, Config{Dialect: dialect, Logger: logger})
			model := Model[int]{Name: "items", Columns: []string{"id", "value"}}
			id, value := BindNumberColumn[int, int](&model, 0), BindColumn[int, int](&model, 1)
			base := model.Query(db).Filter(id.Gte(1), id.Lte(100))
			change := value.Set(7)
			for range 3 {
				if n, err := base.Update(t.Context(), change); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				saved := conn.args
				if n, err := base.Filter(id.Ne(50)).Update(t.Context(), value.Set(9)); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				if len(saved) != 3 || saved[0].Value != int64(7) || saved[1].Value != int64(1) || saved[2].Value != int64(100) {
					t.Fatal("saved driver bindings changed", saved)
				}
				if len(conn.args) != 4 || conn.args[0].Value != int64(9) || conn.args[1].Value != int64(1) || conn.args[2].Value != int64(100) || conn.args[3].Value != int64(50) {
					t.Fatal("additional predicate lost its binding", conn.args)
				}
			}
			if len(records) != 6 {
				t.Fatal("missing logged updates", records)
			}
			for i, args := range records {
				want := []any{7, 1, 100}
				if i%2 != 0 {
					want = []any{9, 1, 100, 50}
				}
				if !reflect.DeepEqual(args, want) {
					t.Fatal("logged bindings changed", args, want)
				}
			}
		})
	}
}
