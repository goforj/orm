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
			base := q.Report(&r).GroupBy(c.LastStatus, c.Enabled).Count(&r.Total)
			groups := base.Sum(c.ID.As(&r.Sum)).
				Min(c.ID.As(&r.First)).
				Max(c.ID.As(&r.Last)).
				CountDistinct(c.Name, &r.Distinct).
				Avg(orm.As(c.ID, &r.Mean)).
				Sort(orm.Desc(&r.Total), orm.Asc(&r.LastStatus))
			filtered := groups.Having(orm.Gte(&r.Total, 2)).Having(orm.Lt(&r.Sum, 9))
			var got []report
			err := filtered.Scan(ctx, &got)
			want := []report{{2, "down", true, 8, 3, 5, 2, 4, nil}, {2, "up", true, 3, 1, 2, 2, 1.5, nil}}
			if err != nil || !reflect.DeepEqual(got, want) || len(events) != 1 || events[0].Rows != 2 || events[0].Operation != "aggregate" {
				t.Fatal(got, err, events)
			}
			byStatus := q.GroupBy(c.Enabled, c.LastStatus)
			ranked := byStatus.HavingAtLeast(2).OrderByCountDesc()
			counts, err := ranked.Limit(1).Offset(1).Count(ctx)
			if err != nil || len(counts) != 1 || counts[0].Count != 2 || !counts[0].Key.Enabled || counts[0].Key.LastStatus != "up" || counts[0].Key.ID != 0 || len(events) != 2 || events[1].Rows != 1 {
				t.Fatal(counts, err, events)
			}
			all, err := byStatus.Count(ctx)
			if err != nil || len(all) != 3 || all[0].Count != 1 || all[0].Key.Enabled {
				t.Fatal(all, err)
			}
			top, err := q.GroupBy(c.LastStatus).OrderByCountDesc().Limit(1).Count(ctx)
			if err != nil || len(top) != 1 || top[0].Count != 3 || top[0].Key.LastStatus != "up" {
				t.Fatal(top, err)
			}
			none, err := ranked.HavingAtLeast(3).Count(ctx)
			if err != nil || none == nil || len(none) != 0 {
				t.Fatal(none, err)
			}
			var page []report
			err = groups.Limit(1).Offset(1).Scan(ctx, &page)
			if err != nil || !reflect.DeepEqual(page, want[1:]) {
				t.Fatal(page, err)
			}
			var last []report
			err = groups.Offset(2).Scan(ctx, &last)
			if err != nil || len(last) != 1 || last[0].Total != 1 || last[0].Enabled {
				t.Fatal(last, err)
			}
			var empty []report
			err = groups.Limit(0).Scan(ctx, &empty)
			if err != nil || empty == nil || len(empty) != 0 {
				t.Fatal(empty, err)
			}
			type scalar struct {
				Total int64
				Last  *int64
			}
			var result scalar
			var totals []scalar
			err = q.Filter(c.ID.Lt(0)).Report(&result).Count(&result.Total).Max(orm.As(c.ID, &result.Last)).Scan(ctx, &totals)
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
	byTenant := q.GroupBy(c.TenantID)
	counts, err := byTenant.Count(ctx)
	if err != nil || len(counts) != 1 || counts[0].Key.TenantID != 1 || counts[0].Count != 2 {
		t.Fatal(counts, err)
	}
	for _, invalid := range []orm.Groups[catalog.Account]{
		{}, q.GroupBy(nil), q.GroupBy(c.ID, c.ID), q.GroupBy(c.Version, orm.Column[catalog.Account, int64]{}),
		q.Limit(1).GroupBy(c.ID), byTenant.Limit(-1), byTenant.Offset(-1),
	} {
		if got, err := invalid.Count(ctx); err == nil || got != nil {
			t.Fatal(got, err)
		}
	}
	report := q.Filter(c.Version.Gt(0)).Report(&r).Max(c.Version).Having(orm.Gte(&r.Version, 1))
	var got []latest
	err = report.Scan(ctx, &got)
	if err != nil || !reflect.DeepEqual(got, []latest{{1, 2}}) {
		t.Fatal(got, err)
	}
	if err := (catalog.Account{}).Query(db.Shard("missing")).Report(&r).Max(c.Version).Scan(ctx, &got); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := report.Scan(cancelled, &got); !errors.Is(err, context.Canceled) {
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
	var rows []row
	total := &r.Total
	group := q.Report(&r).Count(total)
	for i, g := range []orm.Report[catalog.Account]{
		{}, q.Report(&r), q.Report(&r).Count(total).Count(total), q.Report(&r).Count(&other.Total), q.Report((*row)(nil)).Count(total),
		q.Report(&r).Sum(orm.As(orm.Column[catalog.Account, int64]{}, &r.Total)), group.Max(orm.As((*orm.TextColumn[catalog.Account, string])(nil), &r.Name)), group.CountDistinct(nil, &r.Total), group.Max(nil), group.Max(catalog.Account{}.Columns().ID),
		q.WithTags().Report(&r).Count(total), q.OrderBy("id").Report(&r).Count(total), q.Offset(1).Report(&r).Count(total), q.Limit(1).Report(&r).Count(total), q.ForUpdate().Report(&r).Count(total),
		q.Where("missing = ?", 1).Report(&r).Count(total), group.Limit(-1), group.Offset(-1),
		group.Having(orm.Eq(&r.Name, "bad")), group.Having(orm.Eq((*int64)(nil), 1)), group.Having(orm.Gt(&other.Total, 1)),
		group.Sort(orm.Asc(&other.Name)), group.Sort(orm.Desc((*int64)(nil))),
	} {
		if err := g.Scan(ctx, &rows); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	if err := q.Report(new(string)).Count(total).Scan(ctx, &rows); err == nil {
		t.Fatal("accepted scalar report")
	}
	var unknown struct{ Unknown, Total int64 }
	if err := q.Report(&unknown).Count(&unknown.Total).Scan(ctx, new([]struct{ Unknown, Total int64 })); err == nil {
		t.Fatal("accepted unknown key")
	}
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name) VALUES (1,1,'text')"); err != nil {
		t.Fatal(err)
	}
	var invalid struct {
		Name  int
		Total int64
	}
	var bad []struct {
		Name  int
		Total int64
	}
	if err := q.Report(&invalid).Count(&invalid.Total).Scan(ctx, &bad); err == nil || bad != nil {
		t.Fatal("partial results after scan error", bad, err)
	}
	many := make([]int, 999)
	if err := q.WhereIn("id", many).Report(&r).Count(total).Having(orm.Gte(&r.Total, 1)).Scan(ctx, &rows); err == nil {
		t.Fatal("ignored aggregate parameter budget")
	}
	if err := group.Having(orm.Lte(&r.Total, 1)).Having(orm.Ne(&r.Total, 2)).Scan(ctx, &rows); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
}

// TestAmbiguousGroup rejects two report fields that would consume the same inferred measure.
func TestAmbiguousGroup(t *testing.T) {
	_, db := catalogDB(t)
	q := catalog.Account{}.Query(db)
	var r struct{ ID, Id int64 }
	c := catalog.Account{}.Columns()
	if err := q.Report(&r).Max(c.ID).Min(c.Version).Scan(t.Context(), new([]struct{ ID, Id int64 })); err == nil {
		t.Fatal("ambiguous projection")
	}
}

// TestGroupedBindings rejects selectors from a second binding even if both mappings name the same table.
func TestGroupedBindings(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(poolFor(t, orm.SQLite), orm.Config{Dialect: orm.SQLite})
	type record struct {
		ID   int64
		Name string
	}
	model := orm.Model[record]{Name: "monitors", Columns: []string{"id", "name"}}
	name := orm.BindColumn[record, string](&model, 1)
	if _, err := model.Query(db).GroupBy(name).Count(ctx); err == nil {
		t.Fatal("missing scan binding")
	}
	if _, err := model.Query(db).Where("id = ?", 1).Select(name).Update(ctx, record{}); err == nil {
		t.Fatal("missing value binding")
	}
	model.Bind = func(r *record, d []any) { d[0], d[1] = &r.ID, &r.Name }
	model.Values = func(r *record, d []any) { d[0] = r.Name }
	other := model
	if _, err := other.Query(db).GroupBy(name).Count(ctx); err == nil {
		t.Fatal("foreign group binding")
	}
	if _, err := other.Query(db).Where("id = ?", 1).Select(name).Update(ctx, record{}); err == nil {
		t.Fatal("foreign update binding")
	}
	model.Columns = []string{"id", "name desc"}
	if _, err := model.Query(db).GroupBy(orm.BindColumn[record, string](&model, 1)).Count(ctx); err == nil {
		t.Fatal("invalid group identifier")
	}
}
