package dashboard_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkList checks branch isolation, pagination boundaries and the cost of summaries with preloads.
func checkList(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	if err := db.Exec("INSERT INTO monitors (id,name,enabled) VALUES (1,'Checkout',TRUE),(2,'Checkout',TRUE),(3,'Web',FALSE),(4,'Web',TRUE)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO checks (id,monitor_id,status) VALUES (1,2,'up')").Error; err != nil {
		t.Fatal(err)
	}
	active := uptime.Monitor{}.Query(db).Where("enabled = ?", true)
	firstPage := active.OrderBy("name").WithChecks().Limit(2)
	page := firstPage.Offset(1)
	reads := 0
	var statement string
	countRead := func(tx *gorm.DB) {
		reads++
		statement = strings.ToLower(tx.Statement.SQL.String())
	}
	if err := db.Callback().Row().After("gorm:row").Register("list:read", countRead); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().After("gorm:query").Register("list:query", countRead); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		query uptime.MonitorQuery
		total int64
	}{
		{page, 3}, {active.WithChecks().Offset(90).Limit(0), 3}, {page.Where("name = ?", "Missing"), 0},
	} {
		reads = 0
		n, err := tc.query.Count(ctx)
		if err != nil || n != tc.total || reads != 1 {
			t.Fatal("count", n, reads, err)
		}
		if !strings.HasPrefix(statement, "select count(*) from ") || strings.Contains(statement, "limit") || strings.Contains(statement, "order by") {
			t.Fatal("count materialized or paginated the root", statement)
		}
		found, err := tc.query.Exists(ctx)
		if err != nil || found != (tc.total != 0) || reads != 2 {
			t.Fatal("exists", found, reads, err)
		}
		if !strings.HasPrefix(statement, "select 1 from ") || !strings.Contains(statement, "limit") || strings.Contains(statement, "offset") {
			t.Fatal("existence probe", statement)
		}
	}
	reads = 0
	m, err := page.First(ctx)
	if err != nil || m.ID != 2 || len(m.Checks) != 1 || reads != 2 {
		t.Fatal("first with children", m, reads, err)
	}
	top, err := firstPage.First(ctx)
	if err != nil || top.ID != 1 {
		t.Fatal("independent branch", top, err)
	}
	for _, empty := range []uptime.MonitorQuery{page.Offset(12), page.Limit(0), page.Where("id = ?", 3)} {
		reads = 0
		row, err := empty.First(ctx)
		if !errors.Is(err, gorm.ErrRecordNotFound) || row.ID != 0 || reads != 1 {
			t.Fatal("empty first", row, reads, err)
		}
	}
	for _, tc := range []struct {
		offset, limit, want int
		first               int64
	}{{2, 2, 1, 4}, {1, -1, 2, 2}, {-1, 2, 2, 1}, {0, 0, 0, 0}, {8, 2, 0, 0}} {
		result, err := dashboard.ActivePage(ctx, db, tc.offset, tc.limit, true)
		if err != nil || result.Total != 3 || len(result.Monitors) != tc.want || (tc.want > 0 && (result.Monitors[0].ID != tc.first || result.Monitors[0].Checks == nil)) {
			t.Fatal(tc, result, err)
		}
	}
	rows, err := active.Offset(1).All(ctx)
	if err != nil || len(rows) != 2 || rows[0].ID != 2 {
		t.Fatal("offset alone", rows, err)
	}
	scoped := active.Offset(1)
	if _, err := scoped.Update(ctx, uptime.MonitorStatusUpdate{}); err == nil {
		t.Fatal("offset update")
	}
	if err := (uptime.Monitor{}).Query(db).Offset(1).Delete(ctx, 1); err == nil {
		t.Fatal("offset delete")
	}
	failed := db.Session(&gorm.Session{})
	failure := errors.New("connection unavailable")
	failed.AddError(failure)
	if found, err := (uptime.Monitor{}).Query(failed).Exists(ctx); found || !errors.Is(err, failure) {
		t.Fatal(found, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := page.First(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := page.Count(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := page.Exists(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// checkQueryBranches exercises concurrent extensions of the same root and child filters.
func checkQueryBranches(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Exec("INSERT INTO monitors (id,name) VALUES (1,'API'),(2,'API'),(3,'API')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO checks VALUES (1,1,'up'),(2,1,'down'),(3,2,'up'),(4,2,'down'),(5,3,'up'),(6,3,'down')").Error; err != nil {
		t.Fatal(err)
	}
	monitor := uptime.Monitor{}
	checks := monitor.WithChecks().Where("id > ?", 0).OrderBy("monitor_id")
	base := monitor.Query(db).Where("enabled = ?", true).Where("name = ?", "API").Where("id > ?", 0).
		OrderBy("name").OrderBy("enabled").OrderBy("last_status").With(checks)
	var workers sync.WaitGroup
	for i := range 32 {
		workers.Go(func() {
			branch := base
			status := "up"
			want := [2]int64{1, 2}
			if i%2 == 0 {
				branch = branch.Where("id < ?", 3).OrderBy("id")
			} else {
				branch = branch.Where("id > ?", 1).OrderByDesc("id")
				status = "down"
				want = [2]int64{3, 2}
			}
			rows, err := branch.With(monitor.WithChecks().Where("status = ?", status)).All(t.Context())
			if err != nil || len(rows) != len(want) {
				t.Errorf("branch %d: %v, %v", i, rows, err)
				return
			}
			for j, row := range rows {
				if row.ID != want[j] || len(row.Checks) != 1 || row.Checks[0].Status != status || row.Checks[0].MonitorID != row.ID {
					t.Errorf("branch %d: unexpected row %+v", i, row)
				}
			}
		})
	}
	workers.Wait()
	rows, err := base.All(t.Context())
	if err != nil || len(rows) != 3 {
		t.Fatal("base query", rows, err)
	}
	for i, row := range rows {
		if row.ID != int64(i+1) || len(row.Checks) != 2 {
			t.Fatal("base query inherited branch constraints", row)
		}
	}
}
