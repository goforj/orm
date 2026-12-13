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
			var r report
			c := dashboard.Monitor{}.Columns()
			base := orm.GroupBy(q, &r).Count(&r.Total)
			groups := base.Sum(orm.As(c.ID, &r.Sum)).
				Min(orm.As(c.ID, &r.First)).
				Max(orm.As(c.ID, &r.Last)).
				CountDistinct(c.Name, &r.Distinct).
				Avg(orm.As(c.ID, &r.Mean)).
				Sort(orm.Desc(&r.Total), orm.Asc(&r.LastStatus))
			filtered := groups.Having(orm.Gte(&r.Total, 2)).Having(orm.Lt(&r.Sum, 9))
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
			var result scalar
			totals, err := orm.GroupBy(q.Filter(c.ID.Lt(0)), &result).Count(&result.Total).Max(orm.As(c.ID, &result.Last)).All(ctx)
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
	var r latest
	c := catalog.Account{}.Columns()
	report := orm.GroupBy(q.Filter(c.Version.Gt(0)), &r).Max(c.Version).Having(orm.Gte(&r.Version, 1))
	got, err := report.All(ctx)
	if err != nil || !reflect.DeepEqual(got, []latest{{1, 2}}) {
		t.Fatal(got, err)
	}
	if _, err := orm.GroupBy(catalog.Account{}.Query(db.Shard("missing")), &r).Max(c.Version).All(ctx); !errors.Is(err, orm.ErrScope) {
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
	var r, other row
	total := &r.Total
	group := orm.GroupBy(q, &r).Count(total)
	for i, g := range []orm.Grouped[row, catalog.Account]{
		{}, orm.GroupBy(q, &r), orm.GroupBy(q, &r).Count(total).Count(total), orm.GroupBy(q, &r).Count(&other.Total), orm.GroupBy(q, (*row)(nil)).Count(total),
		orm.GroupBy(q, &r).Sum(orm.As(orm.Column[catalog.Account, int64]{}, &r.Total)), group.CountDistinct(nil, &r.Total), group.Max(nil), group.Max(catalog.Account{}.Columns().ID),
		orm.GroupBy(q.WithTags(), &r).Count(total), orm.GroupBy(q.OrderBy("id"), &r).Count(total), orm.GroupBy(q.Offset(1), &r).Count(total), orm.GroupBy(q.Limit(1), &r).Count(total), orm.GroupBy(q.ForUpdate(), &r).Count(total),
		orm.GroupBy(q.Where("missing = ?", 1), &r).Count(total), group.Limit(-1), group.Offset(-1),
		group.Having(orm.Eq(&r.Name, "bad")), group.Having(orm.Eq((*int64)(nil), 1)), group.Having(orm.Gt(&other.Total, 1)),
		group.Sort(orm.Asc(&other.Name)), group.Sort(orm.Desc((*int64)(nil))),
	} {
		if _, err := g.All(ctx); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	if _, err := orm.GroupBy(q, new(string)).Count(total).All(ctx); err == nil {
		t.Fatal("accepted scalar report")
	}
	var unknown struct{ Unknown, Total int64 }
	if _, err := orm.GroupBy(q, &unknown).Count(&unknown.Total).All(ctx); err == nil {
		t.Fatal("accepted unknown key")
	}
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name) VALUES (1,1,'text')"); err != nil {
		t.Fatal(err)
	}
	var invalid struct {
		Name  int
		Total int64
	}
	if rows, err := orm.GroupBy(q, &invalid).Count(&invalid.Total).All(ctx); err == nil || rows != nil {
		t.Fatal("partial results after scan error", rows, err)
	}
	many := make([]int, 999)
	if _, err := orm.GroupBy(q.WhereIn("id", many), &r).Count(total).Having(orm.Gte(&r.Total, 1)).All(ctx); err == nil {
		t.Fatal("ignored aggregate parameter budget")
	}
	if rows, err := group.Having(orm.Lte(&r.Total, 1)).Having(orm.Ne(&r.Total, 2)).All(ctx); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
}

// TestAmbiguousGroup rejects two report fields that would consume the same inferred measure.
func TestAmbiguousGroup(t *testing.T) {
	_, db := catalogDB(t)
	q := catalog.Account{}.Query(db)
	var r struct{ ID, Id int64 }
	c := catalog.Account{}.Columns()
	if _, err := orm.GroupBy(q, &r).Max(c.ID).Min(c.Version).All(t.Context()); err == nil {
		t.Fatal("ambiguous projection")
	}
}
