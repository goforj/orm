package dashboard_test

import (
	"context"
	"errors"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkDeferredLoads verifies that only requested edges are replaced, including on reload.
func checkDeferredLoads(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO checks VALUES (1,1,'up'),(2,1,'down'),(3,2,'up')",
		"INSERT INTO notes VALUES (1,2,'check','timeout'),(2,1,'monitor','maintenance')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	var reads int
	if err := db.Callback().Row().After("gorm:row").Register("deferred:reads", func(*gorm.DB) { reads++ }); err != nil {
		t.Fatal(err)
	}
	m := uptime.Monitor{}
	rows := []uptime.Monitor{{ID: 2}, {ID: 1, Name: "local"}, {ID: 1}}
	query := m.Query(db)
	if err := query.WithChecks().WithChecks(uptime.Check{}.WithNotes()).Load(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if reads != 2 || len(rows[0].Checks) != 1 || rows[1].Name != "local" || len(rows[1].Checks) != 2 || len(rows[2].Checks) != 2 ||
		len(rows[1].Checks[1].Notes) != 1 || rows[1].Checks[1].Notes[0].Body != "timeout" {
		t.Fatal("nested load", reads, rows)
	}
	if err := query.With(m.WithChecks().Where("status = ?", "down")).Load(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if reads != 3 || rows[0].Checks == nil || len(rows[0].Checks) != 0 || len(rows[1].Checks) != 1 || rows[1].Checks[0].ID != 2 {
		t.Fatal("filtered reload", reads, rows)
	}
	// The first edge succeeds before the invalid nested query fails.
	bad := query.WithNotes().WithChecks(uptime.Check{}.WithNotes().Where("missing_column = ?", 1))
	if err := bad.Load(ctx, rows); err == nil || rows[1].Notes != nil || len(rows[1].Checks) != 1 {
		t.Fatal("published a partial graph", rows, err)
	}
	reads = 0
	for _, invalid := range []uptime.MonitorQuery{
		query.Where("id = ?", 1), query.Limit(1), query.Offset(1), query.OrderBy("id"),
		m.Query(db.Where("id = ?", 1)), m.Query(db.Joins("JOIN users ON users.id = monitors.owner_id")),
		query.With(nil),
	} {
		if err := invalid.WithChecks().Load(ctx, rows); err == nil {
			t.Fatal("accepted a root condition or invalid path")
		}
	}
	failed := db.Session(&gorm.Session{})
	failed.AddError(gorm.ErrInvalidDB)
	if err := m.Query(failed).WithChecks().Load(ctx, rows); !errors.Is(err, gorm.ErrInvalidDB) {
		t.Fatal("connection error", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := query.WithChecks().Load(canceled, rows); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled load", err)
	}
	if err := query.Load(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := query.WithChecks().Load(ctx, nil); err != nil || reads != 0 {
		t.Fatal("unexpected read", reads, err)
	}
	rollback := errors.New("discard pending child")
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO checks VALUES (4,2,'pending')").Error; err != nil {
			return err
		}
		if err := m.Query(tx).WithChecks().Load(ctx, rows); err != nil {
			return err
		}
		if len(rows[0].Checks) != 2 || rows[0].Checks[1].Status != "pending" {
			t.Fatal("missing pending child", rows[0])
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := query.WithChecks().Load(ctx, rows); err != nil || len(rows[0].Checks) != 1 {
		t.Fatal("rolled back child", rows[0], err)
	}
}
