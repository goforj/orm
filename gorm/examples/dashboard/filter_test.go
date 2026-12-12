package dashboard_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkFilterComposition exercises the same owner scope in a read, a subquery, and a conditional update.
func checkFilterComposition(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, stmt := range []string{
		"INSERT INTO users VALUES (1,'North'), (2,'South')",
		"INSERT INTO monitors (id,name,last_status,owner_id) VALUES (1,'API','up',1),(2,'DNS','down',1),(3,'DNS','down',2),(4,'Mail','up',NULL)",
		"INSERT INTO checks VALUES (1,2,'late'),(2,3,'late')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	root := uptime.Monitor{}.Query(db)
	owned := root.Where("owner_id = ?", 1)
	checkDynamicFilters(t, root, owned)
	alerts := owned.Where("name = ?\nOR\nlast_status = ?", "API", "down")
	got, err := orm.Values[int64](ctx, alerts, "id")
	if err != nil || !slices.Equal(got, []int64{1, 2}) {
		t.Fatal("grouped read", got, err)
	}
	n, err := owned.Where("name = ? -- display name", "API").Count(ctx)
	if err != nil || n != 1 {
		t.Fatal("filter with a trailing comment", n, err)
	}
	late := db.Table("checks").Select("monitor_id").Where("status = ?", "late")
	got, err = orm.Values[int64](ctx, alerts.Where("id IN (?)", late), "id")
	if err != nil || !slices.Equal(got, []int64{2}) {
		t.Fatal("bound subquery", got, err)
	}
	for _, ids := range [][]int64{nil, {}, {2, 3}} {
		n, err := owned.Where("id IN ?", ids).Count(ctx)
		if err != nil || n != int64(min(1, len(ids))) {
			t.Fatal(ids, n, err)
		}
	}
	n, err = alerts.Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "acknowledged"})
	if err != nil || n != 2 {
		t.Fatal("grouped update", n, err)
	}
	status, err := orm.Value[string](ctx, root.Where("owner_id = ?", 2), "last_status")
	if err != nil || status != "down" {
		t.Fatal("other owner", status, err)
	}
	checkFilterBuffers(t, root)
	n, err = root.Where("owner_id IS NULL").Count(ctx)
	if err != nil || n != 1 {
		t.Fatal("NULL", n, err)
	}
}

// checkDynamicFilters compares optional search inputs, tenant boundaries and SQL NULL behavior.
func checkDynamicFilters(t *testing.T, root, owned uptime.MonitorQuery) {
	t.Helper()
	ctx := t.Context()
	expect := func(q uptime.MonitorQuery, want ...int64) {
		t.Helper()
		got, err := orm.Values[int64](ctx, q, "id")
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ids %v, want %v: %v", got, want, err)
		}
	}
	expect(dashboard.MonitorFilter{}.Apply(owned), 1, 2)
	expect(dashboard.MonitorFilter{Statuses: []string{}}.Apply(owned))
	expect(dashboard.MonitorFilter{Search: "down"}.Apply(owned), 2)
	expect(dashboard.MonitorFilter{Search: "' OR 1=1 --"}.Apply(owned))
	f := dashboard.MonitorFilter{Statuses: []string{"up", "down"}, ExcludedIDs: []int64{1, 3}}
	selected := f.Apply(owned)
	clear(f.Statuses)
	clear(f.ExcludedIDs)
	expect(selected, 2)
	if rows, err := selected.WithChecks().All(ctx); err != nil || len(rows) != 1 || len(rows[0].Checks) != 1 {
		t.Fatal("scoped load", rows, err)
	}
	expect(root.Where("owner_id IS NULL"), 4)
	expect(root.Where("owner_id IS NOT NULL"), 1, 2, 3)
	expect(owned.Where("id BETWEEN ? AND ?", 2, 3), 2)
	expect(owned.Where("name LIKE ?", "D%"), 2)
	expect(owned.Where("NOT (name = ? OR last_status = ?)", "API", "unknown"), 2)
	for _, empty := range []any{nil, []int64(nil), []string{}} {
		expect(root.WhereIn("owner_id", empty))
		expect(root.WhereNotIn("owner_id", empty), 1, 2, 3, 4)
		expect(owned.WhereNotIn("id", empty), 1, 2)
		if n, err := root.WhereNotIn("id", empty).DeleteWhere(ctx); err == nil || n != 0 {
			t.Fatal("empty exclusion enabled delete", n, err)
		}
		if n, err := root.WhereIn("id", empty).DeleteWhere(ctx); err != nil || n != 0 {
			t.Fatal("empty inclusion", n, err)
		}
	}
	type names []string
	expect(owned.WhereIn("name", names{"DNS", "DNS"}), 2)
	expect(root.WhereNotIn("owner_id", []int64{1}), 3)
	expect(root.WhereNotIn("owner_id", []int64{1, 2}))
	expect(root.WhereIn("owner_id", []any{1, nil}), 1, 2)
	expect(root.WhereNotIn("owner_id", []any{1, nil}))
	for _, bad := range []uptime.MonitorQuery{
		owned.WhereIn("name) OR true --", []string{"API"}), owned.WhereNotIn("unknown", nil), owned.WhereIn("name", "DNS"), owned.WhereNotIn("id", 1),
	} {
		if _, err := bad.All(ctx); err == nil {
			t.Fatal("invalid filter accepted")
		}
		if n, err := bad.DeleteWhere(ctx); err == nil || n != 0 {
			t.Fatal("bad filter enabled delete", n, err)
		}
	}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if i%2 == 0 {
				expect(selected, 2)
			} else {
				expect(owned.WhereNotIn("name", names{"DNS"}), 1)
			}
		})
	}
	wg.Wait()
	if n, err := selected.UpdateColumn(ctx, "enabled", false); err != nil || n != 1 {
		t.Fatal("scoped update", n, err)
	}
	expect(root.Where("enabled = ?", false), 2)
	expect(owned, 1, 2)
	expect(root, 1, 2, 3, 4)
}

// FuzzMonitorFilter compares a scoped search with an independent in-memory selection.
func FuzzMonitorFilter(f *testing.F) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		f.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		f.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	f.Cleanup(func() { pool.Close() })
	if err := db.Exec("CREATE TABLE monitors (id INTEGER PRIMARY KEY,owner_id INTEGER,name TEXT,last_status TEXT)").Error; err != nil {
		f.Fatal(err)
	}
	records := []struct {
		owner        int64
		name, status string
	}{{1, "api", "up"}, {1, "dns", "down"}, {2, "api", "down"}, {2, "web", "late"}}
	for i, r := range records {
		if err := db.Exec("INSERT INTO monitors VALUES(?,?,?,?)", i+1, r.owner, r.name, r.status).Error; err != nil {
			f.Fatal(err)
		}
	}
	q := uptime.Monitor{}.Query(db)
	f.Add(int64(1), true, []byte{}, []byte{}, "")
	f.Add(int64(2), false, []byte{}, []byte{}, "")
	f.Add(int64(1), false, []byte{1, 1, 2}, []byte{1, 3}, "down")
	f.Add(int64(2), true, []byte{0}, []byte{4}, "' OR 1=1 --")
	f.Fuzz(func(t *testing.T, owner int64, omit bool, states, exclude []byte, search string) {
		if len(states) > 32 || len(exclude) > 32 || len(search) > 32 || strings.ContainsAny(search, "%_\x00") {
			t.Skip()
		}
		for _, c := range search {
			if c < 32 || c > 126 {
				t.Skip()
			}
		}
		filter := dashboard.MonitorFilter{Search: strings.ToLower(search)}
		if !omit {
			filter.Statuses = make([]string, len(states))
			for i, v := range states {
				filter.Statuses[i] = []string{"up", "down", "late"}[v%3]
			}
		}
		for _, v := range exclude {
			filter.ExcludedIDs = append(filter.ExcludedIDs, int64(v%6))
		}
		var want []int64
		for i, r := range records {
			id := int64(i + 1)
			if r.owner != owner || slices.Contains(filter.ExcludedIDs, id) {
				continue
			}
			if !omit && !slices.Contains(filter.Statuses, r.status) {
				continue
			}
			if strings.Contains(r.name, filter.Search) || strings.Contains(r.status, filter.Search) {
				want = append(want, id)
			}
		}
		got, err := orm.Values[int64](t.Context(), filter.Apply(q.Where("owner_id = ?", owner)), "id")
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("ids %v, want %v: %v", got, want, err)
		}
	})
}

// checkFilterBuffers reuses the same request buffers before executing a write and preload.
func checkFilterBuffers(t *testing.T, root uptime.MonitorQuery) {
	t.Helper()
	ctx := t.Context()
	type identifiers []int64
	ids := identifiers{2}
	statuses := []string{"late"}
	selected := root.Where("id IN ?", ids)
	checks := uptime.Monitor{}.WithChecks().Where("status IN ?", statuses)
	ids[0] = 3
	statuses[0] = "ok"
	if n, err := selected.Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "edited"}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	rows, err := root.Where("last_status = ?", "edited").With(checks).All(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != 2 || len(rows[0].Checks) != 1 || rows[0].Checks[0].ID != 1 {
		t.Fatal(rows, err)
	}
}
