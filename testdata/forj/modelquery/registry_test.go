package history

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"testing"
	"time"

	"example.com/ormdemo/internal/resources/database"
)

//go:embed schema.sql
var schema string

// TestScopedHistory binds a filtered root and its eager load to the registry transaction.
func TestScopedHistory(t *testing.T) {
	ctx := t.Context()
	registry := database.NewIsolatedSQLiteConnections(t.TempDir(), "history")
	t.Cleanup(func() {
		if err := registry.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	db, err := registry.For(ctx).Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range strings.Split(schema, ";") {
		if strings.TrimSpace(q) != "" {
			if err := db.Exec(q).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := db.Exec("INSERT INTO entries (id,title) VALUES (1,'selected'),(2,'other')").Error; err != nil {
		t.Fatal(err)
	}
	stop := errors.New("rollback history")
	err = registry.Transaction(ctx, func(ctx context.Context) error {
		tx, err := registry.For(ctx).Default()
		if err != nil {
			return err
		}
		stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		for _, rev := range []Revision{{EntryID: 1, ReviewedAt: &stamp}, {EntryID: 1}} {
			if err := (Revision{}).Query(tx).Insert(ctx, &rev); err != nil {
				return err
			}
		}
		got, err := (Entry{}).Query(tx.Where("entries.title = ?", "selected")).WithRevisions().All(ctx)
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].ID != 1 || got[0].CreatedAt.IsZero() || len(got[0].Revisions) != 2 || got[0].Revisions[0].ReviewedAt == nil || !got[0].Revisions[0].ReviewedAt.Equal(stamp) || got[0].Revisions[1].ReviewedAt != nil {
			t.Fatalf("unexpected transaction read: %+v", got)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	rows, err := (Revision{}).Query(db).All(ctx)
	if err != nil || len(rows) != 0 {
		t.Fatalf("revisions after rollback: %+v, %v", rows, err)
	}
}
