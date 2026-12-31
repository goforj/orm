package main

import (
	"database/sql"
	"os"
	"testing"

	"example.com/app/dashboard"
	"goforj.dev/orm"
	"goforj.dev/orm/ormtest"
	"goforj.dev/sqlite"
)

// openDashboard opens the SQLite file populated by the README walkthrough.
func openDashboard(t *testing.T) orm.DB {
	t.Helper()
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	return orm.Open(pool, orm.Config{Dialect: orm.SQLite})
}

// TestMonitor checks that disabling a monitor preserves its name.
func TestMonitor(t *testing.T) {
	db := openDashboard(t)
	ctx := t.Context()
	monitors := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()

	// readme:begin billing
	monitor := dashboard.Monitor{Name: "Billing", Enabled: true}
	err := monitors.Insert(ctx, &monitor)
	// readme:end billing
	if err != nil {
		t.Fatal(err)
	}
	if err := monitors.UpdateOne(ctx, monitor.ID, m.Enabled.Set(false)); err != nil {
		t.Fatal(err)
	}
	row := monitors.WhereID(monitor.ID)
	got := ormtest.First(t, row)
	if got.Enabled || got.Name != "Billing" {
		t.Fatalf("unexpected monitor %+v", got)
	}
	if _, err := row.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	ormtest.RequireMissing(t, row)
}

// TestNotes checks that monitor and check notes stay separate when their owner IDs overlap.
func TestNotes(t *testing.T) {
	db := openDashboard(t)
	q := db.Query[dashboard.Monitor]().
		WhereID(1).
		WithNotes().
		WithChecks(dashboard.Check{}.WithNotes())
	monitor := ormtest.First(t, q)
	if len(monitor.Notes) != 1 || monitor.Notes[0].Body != "primary" {
		t.Fatalf("monitor notes = %v", monitor.Notes)
	}
	if len(monitor.Checks) != 3 {
		t.Fatalf("got %d checks, want 3", len(monitor.Checks))
	}
	var notes []dashboard.Note
	for _, check := range monitor.Checks {
		notes = append(notes, check.Notes...)
	}
	if len(notes) != 1 || notes[0].OwnerID != 3 || notes[0].Body != "timeout" {
		t.Fatalf("check notes = %v", notes)
	}
}
