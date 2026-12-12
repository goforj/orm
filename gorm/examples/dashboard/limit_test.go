package dashboard_test

import (
	"strings"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkLimits exercises a full page with ties, filtered siblings, and nested histories.
func checkLimits(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	monitors := make([]uptime.Monitor, 100)
	for i := range monitors {
		monitors[i].Name = "API"
	}
	m := uptime.Monitor{}
	if err := m.Query(db).InsertMany(ctx, monitors); err != nil {
		t.Fatal(err)
	}
	var checks []uptime.Check
	for _, row := range monitors {
		for _, status := range []string{"up", "up", "down", "up", "up", "up", "up", "down"} {
			checks = append(checks, uptime.Check{MonitorID: row.ID, Status: status})
		}
	}
	if err := (uptime.Check{}).Query(db).InsertManyWithoutIDs(ctx, checks); err != nil {
		t.Fatal(err)
	}
	var statements []string
	if err := db.Callback().Row().After("gorm:row").Register("limits:queries", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}); err != nil {
		t.Fatal(err)
	}
	latest := m.WithChecks().Where("status = ?", "up").OrderByDesc("id").Limit(5)
	page, err := m.Query(db).With(latest).All(ctx)
	if err != nil || len(page) != 100 || len(statements) != 2 || !strings.Contains(statements[1], "ROW_NUMBER() OVER") {
		t.Fatalf("page %d, queries %v, error %v", len(page), statements, err)
	}
	for i, monitor := range page {
		if len(monitor.Checks) != 5 {
			t.Fatal(i, len(monitor.Checks))
		}
		for j, position := range []int{7, 6, 5, 4, 2} {
			if monitor.Checks[j].ID != int64(8*i+position) || monitor.Checks[j].MonitorID != monitor.ID {
				t.Fatal(i, j, monitor.Checks)
			}
		}
	}
	if err := db.Exec("INSERT INTO notes VALUES (1,1,'check','old'),(2,1,'check','new'),(3,1,'monitor','other')").Error; err != nil {
		t.Fatal(err)
	}
	q := m.Query(db).Limit(1)
	notes := uptime.Check{}.WithNotes().OrderByDesc("id").Limit(1)
	statements = nil
	nested, err := q.With(m.WithChecks(notes).OrderBy("id").Limit(1)).First(ctx)
	if err != nil || len(statements) != 3 || len(nested.Checks) != 1 || nested.Checks[0].ID != 1 ||
		len(nested.Checks[0].Notes) != 1 || nested.Checks[0].Notes[0].Body != "new" {
		t.Fatal("nested polymorphic limit", nested, statements, err)
	}
	first, err := q.With(m.WithChecks().OrderBy("status").Limit(1)).First(ctx)
	if err != nil || len(first.Checks) != 1 || first.Checks[0].ID != 3 {
		t.Fatal("tie", first, err)
	}
	empty, err := q.With(latest.Limit(0)).First(ctx)
	if err != nil || empty.Checks == nil || len(empty.Checks) != 0 {
		t.Fatal("empty", empty, err)
	}
	reset, err := q.With(latest, m.WithChecks().Limit(-1)).First(ctx)
	if err != nil || len(reset.Checks) != 6 {
		t.Fatal("reset", reset, err)
	}
	if _, err := q.With(latest.OrderBy("missing")).All(ctx); err == nil {
		t.Fatal("bad order")
	}
	if _, err := (uptime.Check{}).Query(db).With(uptime.Check{}.WithMonitor().Limit(1)).First(ctx); err == nil {
		t.Fatal("accepted limit on reference")
	}
}
