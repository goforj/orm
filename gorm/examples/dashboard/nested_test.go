package dashboard_test

import (
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkNestedSelections verifies that siblings can share a prefix and that a cycle stops at the selected depth.
func checkNestedSelections(t *testing.T, db *gorm.DB, reads *int) {
	t.Helper()
	if err := db.Exec("INSERT INTO notes VALUES (1,1,'check','healthy'),(2,1,'monitor','maintenance')").Error; err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	monitor, check := uptime.Monitor{}, uptime.Check{}
	*reads = 0
	enabled, err := dashboard.EnabledMonitors(ctx, db)
	if err != nil || len(enabled) != 2 || enabled[0].Name != "API" || enabled[1].Name != "DNS" ||
		len(enabled[0].Checks) != 2 || len(enabled[0].Checks[0].Notes) != 1 ||
		enabled[0].Checks[0].Notes[0].Body != "healthy" || len(enabled[0].Checks[1].Notes) != 0 ||
		len(enabled[1].Checks) != 0 || *reads != 3 {
		t.Fatalf("enabled monitors: %+v, %d SELECTs, %v", enabled, *reads, err)
	}
	t.Logf("%d enabled monitors with checks and notes: %d SELECTs", len(enabled), *reads)
	*reads = 0
	owners, err := (uptime.Note{}).Query(db).WithCheck().WithMonitor().All(ctx)
	if err != nil || len(owners) != 2 || owners[0].Check == nil || owners[0].Check.ID != 1 || owners[0].Monitor != nil ||
		owners[1].Monitor == nil || owners[1].Monitor.ID != 1 || owners[1].Check != nil || *reads != 3 {
		t.Fatal("polymorphic owners", owners, *reads, err)
	}
	*reads = 0
	parent, err := monitor.Query(db).WithNotes().WithChecks(check.WithNotes()).ByID(ctx, 1)
	if err != nil || len(parent.Notes) != 1 || parent.Notes[0].Body != "maintenance" || len(parent.Checks) != 2 || len(parent.Checks[0].Notes) != 1 || parent.Checks[0].Notes[0].Body != "healthy" || *reads != 4 {
		t.Fatal("overlapping monitor and check IDs", parent, *reads, err)
	}
	t.Logf("monitor and check with the same ID loaded separate notes in %d SELECTs", *reads)
	*reads = 0
	checks := monitor.WithChecks(check.WithNotes()).OrderByDesc("status").OrderBy("id")
	selected, err := monitor.Query(db).With(checks.Where("status = ? OR status = ?", "up", "down")).Limit(3).All(ctx)
	if err != nil || len(selected) != 3 || len(selected[0].Checks) != 2 || selected[0].Checks[0].Status != "up" || len(selected[0].Checks[0].Notes) != 1 || len(selected[2].Checks) != 0 || *reads != 3 {
		t.Fatal(selected, *reads, err)
	}
	*reads = 0
	page, err := monitor.Query(db).With(checks.Where("status = ?", "down"), monitor.WithChecks(check.WithMonitor())).Limit(3).All(ctx)
	if err != nil || len(page) != 3 || len(page[0].Checks) != 1 || page[0].Checks[0].Monitor == nil || page[1].Checks == nil || len(page[1].Checks) != 0 || *reads != 4 {
		t.Fatal(page, *reads, err)
	}
	hidden, err := check.Query(db).With(check.WithMonitor().Where("id = ?", 99)).ByID(ctx, 1)
	if err != nil || hidden.Monitor != nil {
		t.Fatal(hidden, err)
	}
	if _, err := monitor.Query(db).With(checks.OrderBy("unknown")).All(ctx); err == nil {
		t.Fatal("unmapped order column")
	}
	root := monitor.Query(db)
	notes := root.WithChecks(check.WithNotes())
	both := notes.With(monitor.WithChecks(check.WithMonitor(monitor.WithChecks()), check.WithNotes()))

	*reads = 0
	rows, err := both.Limit(3).All(ctx)
	if err != nil || len(rows) != 3 || len(rows[0].Checks) != 2 || *reads != 5 {
		t.Fatal("branch queries", rows, err, *reads)
	}
	first, second := rows[0].Checks[0], rows[0].Checks[1]
	if len(first.Notes) != 1 || first.Notes[0].Body != "healthy" || first.Notes[0].Check != nil || second.Notes == nil || len(second.Notes) != 0 {
		t.Fatal("notes", first, second)
	}
	if first.Monitor == nil || first.Monitor.Name != "API" || len(first.Monitor.Checks) != 2 || first.Monitor.Checks[0].Monitor != nil || first.Monitor.Checks[0].Notes != nil {
		t.Fatal("nested monitor", first)
	}
	t.Logf("checks with notes and monitor.checks: %d SELECTs including traversal", *reads)
	*reads = 0
	plain, err := notes.ByID(ctx, 1)
	if err != nil || len(plain.Checks) != 2 || plain.Checks[0].Monitor != nil || *reads != 3 {
		t.Fatal("modified base query", plain, err, *reads)
	}
	*reads = 0
	empty, err := both.ByID(ctx, 3)
	if err != nil || empty.Checks == nil || len(empty.Checks) != 0 || *reads != 2 {
		t.Fatal("empty subtree", empty, err, *reads)
	}
	*reads = 0
	branched, err := check.Query(db).With(check.WithNotes(), check.WithMonitor(monitor.WithChecks(check.WithNotes()))).ByID(ctx, 1)
	if err != nil || len(branched.Notes) != 1 || branched.Monitor == nil || len(branched.Monitor.Checks) != 2 || len(branched.Monitor.Checks[0].Notes) != 1 || *reads != 5 {
		t.Fatal("sibling root selections", branched, err, *reads)
	}
	if rows, err := root.With(nil, monitor.WithChecks()).All(ctx); err == nil || rows != nil {
		t.Fatal("invalid root selector", rows, err)
	}
	if rows, err := root.With(monitor.WithChecks(nil)).All(ctx); err == nil || rows != nil {
		t.Fatal("invalid child selector", rows, err)
	}

}
