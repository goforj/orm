package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	"goforj.dev/orm"
)

// TestChangesPolicyRollback keeps retained log arguments and scoped writes independent across buffer reuse.
func TestChangesPolicyRollback(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TEMPORARY TABLE jobs (id INTEGER PRIMARY KEY, tenant INTEGER, title TEXT, status TEXT, deleted_at TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("INSERT INTO jobs VALUES (1, 7, 'old', 'open', NULL), (2, 8, 'old', 'open', NULL), (3, 8, 'old', 'open', '2024-01-01')"); err != nil {
		t.Fatal(err)
	}
	var captured [][]any
	logger := orm.NewLogger(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
		if attr.Key == "args" {
			captured = append(captured, attr.Value.Any().([]any))
		}
		return attr
	}})))
	logger.ShowArgs = true
	type tenantKey struct{}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: logger,
		Policy: func(ctx context.Context, _ orm.Route) ([]orm.Constraint, error) {
			return []orm.Constraint{{Column: "tenant", Value: ctx.Value(tenantKey{})}}, nil
		},
		Hooks: orm.Hooks{After: func(ctx context.Context, _ orm.DB, e orm.Event) error {
			if e.Rows != 1 {
				return sql.ErrNoRows
			}
			if ctx.Value(tenantKey{}) == int64(7) {
				return orm.ErrScope
			}
			return nil
		}},
	})
	model := orm.Model[directCheck]{Name: "jobs", Columns: []string{"id", "tenant", "title", "status", "deleted_at"}, Deleted: "deleted_at"}
	title, status := orm.BindColumn[directCheck, string](&model, 2), orm.BindColumn[directCheck, string](&model, 3)
	for i, tenant := range []int64{7, 8} {
		ctx := context.WithValue(t.Context(), tenantKey{}, tenant)
		err := db.Transaction(ctx, func(tx orm.DB) error {
			change := title.Set([]string{"rejected", "accepted"}[i]).And(status.Set("closed"))
			_, err := model.Query(tx).Where("id > ?", 0).Update(ctx, change)
			return err
		})
		if tenant == 7 && !errors.Is(err, orm.ErrScope) || tenant == 8 && err != nil {
			t.Fatal(tenant, err)
		}
	}
	if len(captured) != 2 || !slices.Equal(captured[0], []any{"rejected", "closed", 0, int64(7)}) || !slices.Equal(captured[1], []any{"accepted", "closed", 0, int64(8)}) {
		t.Fatal("scoped update arguments changed", captured)
	}
	for i, want := range []string{"old/open", "accepted/closed", "old/open"} {
		var got string
		if err := pool.QueryRow("SELECT title || '/' || status FROM jobs WHERE id=?", i+1).Scan(&got); err != nil || got != want {
			t.Fatal(i+1, got, want, err)
		}
	}
}
