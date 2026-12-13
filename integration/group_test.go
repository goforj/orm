package integration_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestGroupedReport checks the same grouped projection with positional and numbered arguments.
func TestGroupedReport(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'a',true,'up'),(2,'b',true,'up'),(3,'c',true,'down'),(4,'d',false,'up'),(5,'e',true,'down')"); err != nil {
				t.Fatal(err)
			}
			var events []orm.Event
			db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error { events = append(events, e); return nil }}})
			type report struct {
				Total                      int64
				LastStatus                 string
				Enabled                    bool
				Sum, First, Last, Distinct int64
				Mean                       float64
				Ignored                    []byte `db:"-"`
			}
			q := dashboard.Monitor{}.Query(db).Where("id > ?", 0)
			ms := []orm.Measure{orm.Sum("id", "Sum"), orm.Min("id", "First"), orm.Max("id", "Last"), orm.Count("Total"), orm.CountDistinct("name", "Distinct"), orm.Avg("id", "Mean")}
			groups := orm.GroupBy[report](q, ms...).OrderByDesc("Total").OrderBy("LastStatus")
			ms[0] = orm.Measure{}
			filtered := groups.Having("Total >= ?", 2).Having("Sum < ?", 9)
			got, err := filtered.All(ctx)
			want := []report{{2, "down", true, 8, 3, 5, 2, 4, nil}, {2, "up", true, 3, 1, 2, 2, 1.5, nil}}
			if err != nil || !reflect.DeepEqual(got, want) || len(events) != 1 || events[0].Rows != 2 || events[0].Operation != "aggregate" {
				t.Fatal(got, err, events)
			}
			page, err := groups.Limit(1).Offset(1).All(ctx)
			if err != nil || !reflect.DeepEqual(page, want[1:]) {
				t.Fatal(page, err)
			}
			last, err := groups.Offset(2).All(ctx)
			if err != nil || len(last) != 1 || last[0].Total != 1 || last[0].Enabled {
				t.Fatal(last, err)
			}
			empty, err := groups.Limit(0).All(ctx)
			if err != nil || empty == nil || len(empty) != 0 {
				t.Fatal(empty, err)
			}
			type scalar struct {
				Total int64
				Last  *int64
			}
			totals, err := orm.GroupBy[scalar](q.Where("id < ?", 0), orm.Count("Total"), orm.Max("id", "Last")).All(ctx)
			if err != nil || !reflect.DeepEqual(totals, []scalar{{0, nil}}) {
				t.Fatal(totals, err)
			}
		})
	}
}

// TestGroupedVisibility prevents tenant and soft-deleted rows from changing summaries.
func TestGroupedVisibility(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name,version,deleted_at) VALUES(1,1,'a',1,NULL),(2,1,'b',2,NULL),(3,2,'other',3,NULL),(4,1,'gone',4,CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	type latest struct{ TenantID, Version int64 }
	q := catalog.Account{}.Query(db)
	report := orm.GroupBy[latest](q.Where("version > ?", 0), orm.Max("version", "Version")).Having("Version >= ?", 1)
	got, err := report.All(ctx)
	if err != nil || !reflect.DeepEqual(got, []latest{{1, 2}}) {
		t.Fatal(got, err)
	}
	if _, err := orm.GroupBy[latest](catalog.Account{}.Query(db.Shard("missing")), orm.Max("version", "Version")).All(ctx); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := report.All(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// TestGroupedErrors rejects ambiguous result shapes and keeps user text out of SQL.
func TestGroupedErrors(t *testing.T) {
	pool, db := catalogDB(t)
	ctx := t.Context()
	q := catalog.Account{}.Query(db)
	type row struct {
		Name  string
		Total int64
	}
	total := orm.Count("Total")
	group := orm.GroupBy[row](q, total)
	for i, g := range []orm.Grouped[row, catalog.Account]{
		{}, orm.GroupBy[row](q), orm.GroupBy[row](q, total, total), orm.GroupBy[row](q, orm.Count("Missing")),
		orm.GroupBy[row](q, orm.Sum("id); DELETE", "Total")), orm.GroupBy[row](q, orm.Measure{}),
		orm.GroupBy[row](q.WithTags(), total), orm.GroupBy[row](q.OrderBy("id"), total),
		orm.GroupBy[row](q.Offset(1), total), orm.GroupBy[row](q.Limit(1), total), orm.GroupBy[row](q.ForUpdate(), total),
		orm.GroupBy[row](q.Where("missing = ?", 1), total), group.Limit(-1), group.Offset(-1),
		group.Having("Name = ?", 1), group.Having("Total > ? OR 1=1", 1), group.Having("Bad > ?", 1),
		group.OrderBy("Total; DROP"), group.OrderByDesc("id"),
	} {
		if _, err := g.All(ctx); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	if _, err := orm.GroupBy[string](q, total).All(ctx); err == nil {
		t.Fatal("accepted scalar report")
	}
	if _, err := orm.GroupBy[struct{ Unknown, Total int }](q, total).All(ctx); err == nil {
		t.Fatal("accepted unknown key")
	}
	if _, err := group.Having("Total = ?", struct{}{}).All(ctx); err == nil {
		t.Fatal("accepted unsupported value")
	}
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name) VALUES (1,1,'text')"); err != nil {
		t.Fatal(err)
	}
	if rows, err := orm.GroupBy[struct {
		Name  int
		Total int64
	}](q, total).All(ctx); err == nil || rows != nil {
		t.Fatal("partial results after scan error", rows, err)
	}
	many := make([]int, 999)
	if _, err := orm.GroupBy[row](q.WhereIn("id", many), total).Having("Total >= ?", 1).All(ctx); err == nil {
		t.Fatal("ignored aggregate parameter budget")
	}
}
