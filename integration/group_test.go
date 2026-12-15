package integration_test

import (
	"context"
	"database/sql"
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
			groups := base.SumAs(c.ID, &r.Sum).
				MinAs(c.ID, &r.First).
				MaxAs(c.ID, &r.Last).
				CountDistinct(c.Name, &r.Distinct).
				AvgAs(c.ID, &r.Mean).
				OrderByDesc(&r.Total).OrderBy(&r.LastStatus)
			filtered := groups.HavingAtLeast(2).Having(&r.Sum, orm.LT, 9)
			got, err := filtered.All(ctx)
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
			totals, err := q.Filter(c.ID.Lt(0)).Report(&result).Count(&result.Total).MaxAs(c.ID, &result.Last).All(ctx)
			if err != nil || !reflect.DeepEqual(totals, []scalar{{0, nil}}) {
				t.Fatal(totals, err)
			}
			type nullable struct {
				Last, First, Sum *int64
				Mean             *float64
				Scanned          sql.Null[int64]
			}
			var n nullable
			values, err := q.Report(&n).MaxAs(c.OwnerID, &n.Last).MinAs(c.OwnerID, &n.First).
				SumAs(c.OwnerID, &n.Sum).AvgAs(c.OwnerID, &n.Mean).MaxAs(c.OwnerID, &n.Scanned).First(ctx)
			if err != nil || values != (nullable{}) {
				t.Fatal(values, err)
			}
		})
	}
}

// TestGroupedVisibility prevents tenant and soft-deleted rows from changing summaries.
func TestGroupedVisibility(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool, db := catalogFor(t, dialect)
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
		report := q.Filter(c.Version.Gt(0)).Report(&r).MaxAs(c.Version, &r.Version).Having(&r.Version, orm.GE, 1)
		got, err := report.All(ctx)
		if err != nil || !reflect.DeepEqual(got, []latest{{1, 2}}) {
			t.Fatal(got, err)
		}
		if _, err := (catalog.Account{}).Query(db.Shard("missing")).Report(&r).MaxAs(c.Version, &r.Version).All(ctx); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := report.All(cancelled); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

// TestGroupedErrors rejects ambiguous result shapes and keeps user text out of SQL.
func TestGroupedErrors(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		ctx := t.Context()
		q := catalog.Account{}.Query(db)
		type row struct {
			Name  string
			Total int64
		}
		var r, other row

		var nilColumn *orm.Column[catalog.Account, int64]
		total := &r.Total
		group := q.Report(&r).Count(total)
		for i, g := range []orm.Report[catalog.Account, row]{
			{}, q.Report(&r), q.Report(&r).Count(total).Count(total), q.Report(&r).Count(&other.Total), q.Report((*row)(nil)).Count(total),
			q.Report(&r).SumAs(orm.Column[catalog.Account, int64]{}, &r.Total), group.MaxAs((*orm.TextColumn[catalog.Account, string])(nil), &r.Name), group.CountDistinct(nil, &r.Total), group.MaxAs(nilColumn, &r.Total), group.MaxAs(catalog.Account{}.Columns().ID, &r.Total),
			q.WithTags().Report(&r).Count(total), q.OrderBy("id").Report(&r).Count(total), q.Offset(1).Report(&r).Count(total), q.Limit(1).Report(&r).Count(total), q.ForUpdate().Report(&r).Count(total),
			q.Where("missing = ?", 1).Report(&r).Count(total), group.Having(total, 0, 1), group.Limit(-1), group.Offset(-1),
			group.Having(&r.Name, orm.EQ, "bad"), group.Having((*int64)(nil), orm.EQ, 1), group.Having(&other.Total, orm.GT, 1),
			group.OrderBy(&other.Name), group.OrderByDesc((*int64)(nil)),
		} {
			if _, err := g.All(ctx); err == nil {
				t.Fatalf("case %d accepted", i)
			}
		}
		if _, err := q.Report(new(string)).Count(total).All(ctx); err == nil {
			t.Fatal("accepted scalar report")
		}
		var unknown struct{ Unknown, Total int64 }
		if _, err := q.Report(&unknown).Count(&unknown.Total).All(ctx); err == nil {
			t.Fatal("accepted unknown key")
		}
		if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name) VALUES (1,1,'text')"); err != nil {
			t.Fatal(err)
		}
		var invalid struct {
			Name  int
			Total int64
		}
		if bad, err := q.Report(&invalid).Count(&invalid.Total).All(ctx); err == nil || bad != nil {
			t.Fatal("partial results after scan error", bad, err)
		}
		budget := 65535
		if dialect == orm.SQLite {
			budget = 999
		}
		many := make([]int, budget)
		if _, err := q.WhereIn("id", many).Report(&r).Count(total).HavingAtLeast(1).All(ctx); err == nil {
			t.Fatal("ignored aggregate parameter budget")
		}
		if rows, err := group.Having(&r.Total, orm.LE, 1).Having(&r.Total, orm.NE, 2).All(ctx); err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
	})
}

// TestAmbiguousGroup rejects two keys that refer to the same mapped column.
func TestAmbiguousGroup(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		q := catalog.Account{}.Query(db)
		var r struct{ ID, Id, Total int64 }
		if _, err := q.Report(&r).Count(&r.Total).All(t.Context()); err == nil {
			t.Fatal("duplicate key")
		}
	})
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

// TestCapturedHaving reuses the binary comparison buffer before executing a report.
func TestCapturedHaving(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE report_bytes(payload BLOB)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("INSERT INTO report_bytes VALUES(X'61')"); err != nil {
		t.Fatal(err)
	}
	m := orm.Model[[]byte]{Name: "report_bytes", Columns: []string{"payload"}}
	q := m.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	col := orm.BindColumn[[]byte, []byte](&m, 0)
	var r struct{ Minimum sql.Null[[]byte] }
	buf := []byte("a")
	report := q.Report(&r).MinAs(col, &r.Minimum).Having(&r.Minimum, orm.EQ, sql.Null[[]byte]{V: buf, Valid: true})
	buf[0] = 'b'
	if rows, err := report.All(t.Context()); err != nil || len(rows) != 1 || !rows[0].Minimum.Valid || string(rows[0].Minimum.V) != "a" {
		t.Fatal(rows, err)
	}
}
