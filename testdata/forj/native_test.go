package integration_test

import (
	"context"
	"testing"

	"example.com/ormdemo/internal/audit"
	"example.com/ormdemo/internal/resources/database"
	"github.com/goforj/orm/native"
)

// TestNativePool verifies a migrated package can reuse the framework's pool outside transactions.
func TestNativePool(t *testing.T) {
	ctx := t.Context()
	connections := database.NewIsolatedSQLiteConnections(t.TempDir(), "app")
	t.Cleanup(func() {
		if err := connections.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	db, err := connections.For(ctx).Default()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE events(id INTEGER PRIMARY KEY,title TEXT NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	event := audit.Event{Title: "created"}
	q := event.Query(native.Open(pool, native.Config{Dialect: native.SQLite}))
	if err := q.Insert(ctx, &event); err != nil {
		t.Fatal(err)
	}
	var title string
	if err := db.Raw("SELECT title FROM events WHERE id=?", event.ID).Scan(&title).Error; err != nil || title != event.Title {
		t.Fatal(title, err)
	}
}
