package integration_test

import (
	"context"
	"errors"
	"testing"

	"example.com/ormdemo/internal/resources/database"
	"github.com/goforj/orm/gorm/internal/testapp/models"
	"github.com/goforj/orm/gorm/internal/testapp/monitoring"
	"gorm.io/gorm"
)

// TestFrameworkTransaction verifies that both APIs share the generated registry's callback context.
func TestFrameworkTransaction(t *testing.T) {
	ctx := t.Context()
	connections := database.NewIsolatedSQLiteConnections(t.TempDir(), "app")
	t.Cleanup(func() {
		if err := connections.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	resolve := func(ctx context.Context) (*gorm.DB, error) { return connections.For(ctx).Default() }
	db, err := resolve(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"CREATE TABLE monitors(id INTEGER PRIMARY KEY,name TEXT NOT NULL, enabled BOOLEAN NOT NULL)", "CREATE TABLE monitor_checks(id INTEGER PRIMARY KEY,probe_ref INTEGER NOT NULL REFERENCES monitors(id),status TEXT NOT NULL,note TEXT)"} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	store := models.OpenStore(resolve, connections.Transaction)
	m := models.Monitor{Name: "payments", Enabled: true}
	if err := store.Monitors.Insert(ctx, &m); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("abort")
	err = store.Transaction(ctx, func(txCtx context.Context) error {
		if err := store.Checks.Insert(txCtx, &models.Check{MonitorID: m.ID, Status: "transient"}); err != nil {
			return err
		}
		if err := store.Transaction(txCtx, func(context.Context) error { return nil }); err == nil {
			return errors.New("nested transaction bypassed the registry")
		}
		raw, err := connections.For(txCtx).Default()
		if err != nil {
			return err
		}
		var count int64
		if err := raw.Table("monitor_checks").Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return errors.New("GORM did not see the typed insert")
		}
		if err := raw.Table("monitors").Where("id = ?", m.ID).Update("enabled", false).Error; err != nil {
			return err
		}
		got, err := store.Monitors.With(store.Monitors.Checks).ByID(txCtx, m.ID)
		if err != nil {
			return err
		}
		if got.Enabled || len(got.Checks) != 1 {
			return errors.New("typed graph missed uncommitted changes")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	got, err := store.Monitors.With(store.Monitors.Checks).ByID(ctx, m.ID)
	if err != nil || !got.Enabled || len(got.Checks) != 0 {
		t.Fatal(got, err)
	}
	check, err := monitoring.NewRepository(store).RecordFailure(ctx, m.ID, nil)
	if err != nil || check.ID == 0 {
		t.Fatal(check, err)
	}
	got, err = store.Monitors.With(store.Monitors.Checks).ByID(ctx, m.ID)
	if err != nil || got.Enabled || len(got.Checks) != 1 {
		t.Fatal(got, err)
	}
}
