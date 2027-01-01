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

// TestMonitorWrites uses one query for the single insert, partial update and batch insert.
func TestMonitorWrites(t *testing.T) {
	db := openDashboard(t)
	ctx := t.Context()
	// readme:begin billing
	monitors := db.Query[dashboard.Monitor]()
	monitor := dashboard.Monitor{
		Name:    "Billing",
		Enabled: true,
	}
	err := monitors.Insert(ctx, &monitor)
	// readme:end billing
	if err != nil {
		t.Fatal(err)
	}
	// readme:begin disable
	m := dashboard.Monitors()
	err = monitors.UpdateOne(
		ctx, monitor.ID, m.Enabled.Set(false),
	)
	// readme:end disable
	if err != nil {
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

	// readme:begin uptime_batch
	batch := []dashboard.Monitor{
		{Name: "API", Enabled: true},
		{Name: "Docs", Enabled: true},
	}
	err = monitors.InsertMany(ctx, batch)
	// readme:end uptime_batch
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range batch {
		row := monitors.WhereID(item.ID)
		if got := ormtest.First(t, row); got.Name != item.Name {
			t.Fatalf("got %s, want %s", got.Name, item.Name)
		}
		if _, err := row.Delete(ctx); err != nil {
			t.Fatal(err)
		}
	}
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

// TestCheckCounts checks the summary alongside the shared read queries.
func TestCheckCounts(t *testing.T) {
	db := openDashboard(t)
	ctx := t.Context()
	m := dashboard.Monitors()
	monitors := db.Query[dashboard.Monitor]()
	checks := db.Query[dashboard.Check]()
	active := monitors.Filter(m.Enabled.Eq(true))

	// readme:begin debug_query
	logged, err := active.Debug().
		WithChecks().
		All(ctx)
	// readme:end debug_query
	if err != nil || len(logged) != 2 {
		t.Fatalf("debug query returned %d monitors, error %v", len(logged), err)
	}

	// readme:begin overview_counts
	type Summary struct {
		Name   string
		Checks int64
	}

	checkHistory := dashboard.Monitor{}.
		WithChecks()
	summaries, err := active.
		Sort(m.ID.Asc()).
		Report[Summary]().
		WithCount(checkHistory).
		All(ctx)
	// readme:end overview_counts
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 2 || summaries[0] != (Summary{"Checkout", 3}) || summaries[1] != (Summary{"Search", 1}) {
		t.Fatalf("unexpected summaries %+v", summaries)
	}
	ormtest.RequireCount(t, checks, summaries[0].Checks+summaries[1].Checks)
}
