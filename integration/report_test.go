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

// TestReports checks page boundaries, argument order and parents with no matching checks.
func TestReports(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{
				"INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'off',false,'up'),(2,'ok',true,'up'),(3,'edge',true,'down'),(4,'last',true,'up')",
				"INSERT INTO checks(id,monitor_id,status) VALUES(1,3,'down'),(2,3,'up'),(3,3,'down')",
				"CREATE TEMPORARY TABLE notes(id BIGINT PRIMARY KEY,owner_id BIGINT,owner_kind VARCHAR(32),body VARCHAR(32))",
				"INSERT INTO notes VALUES(1,3,'monitor','ok'),(2,3,'check','noise')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			reads := 0
			db := orm.Open(pool, orm.Config{Dialect: dialect, Hooks: orm.Hooks{Before: func(_ context.Context, _ orm.DB, e orm.Event) error { reads++; return nil }}})
			type summary struct {
				Failures int64
				ID       int64
				Name     string
				HasNotes bool
			}
			m := dashboard.Monitor{}
			page := m.Query(db).Where("enabled = ?", true).OrderBy("id").Limit(2)
			down := m.WithChecks().Where("status = ?", "down")
			rows, err := orm.ProjectWith[summary](ctx, page, down.Count("Failures"), m.WithNotes().Exists("HasNotes"))
			want := []summary{{ID: 2, Name: "ok"}, {ID: 3, Name: "edge", Failures: 2, HasNotes: true}}
			if err != nil || !reflect.DeepEqual(rows, want) || reads != 1 {
				t.Fatal(rows, reads, err)
			}
			type metric struct{ Value *float64 }
			for i, calc := range []orm.Calculation[dashboard.Monitor]{down.Sum("id", "Value"), down.Avg("id", "Value"), down.Min("id", "Value"), down.Max("id", "Value")} {
				values, err := orm.ProjectWith[metric](ctx, page, calc)
				if err != nil || len(values) != 2 || values[0].Value != nil || values[1].Value == nil || *values[1].Value != []float64{4, 2, 1, 3}[i] {
					t.Fatal(i, values, err)
				}
			}
			type owner struct {
				ID       int64
				Monitors int64
			}
			note := dashboard.Note{}
			notes, err := orm.ProjectWith[owner](ctx, note.Query(db).OrderBy("id"), note.WithMonitor().Count("Monitors"))
			if err != nil || !reflect.DeepEqual(notes, []owner{{1, 1}, {2, 0}}) {
				t.Fatal(notes, err)
			}
			type status struct{ LastStatus string }
			states, err := orm.ProjectWith[status](ctx, page.Offset(1).Limit(1))
			if err != nil || !reflect.DeepEqual(states, []status{{"down"}}) {
				t.Fatal(states, err)
			}
		})
	}
}

// TestReportErrors prevents silent projection changes and invalid SQL.
func TestReportErrors(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		a := catalog.Account{}
		q := a.Query(db)
		p := a.WithTags()
		type report struct{ ID, Tags int64 }
		good := p.Count("Tags")
		for _, c := range [][]orm.Calculation[catalog.Account]{
			nil,
			{good, good},
			{good, p.Count("ID")},
			{p.Count("Missing")},
			{p.Min("bad", "Tags")},
			{p.OrderBy("id").Count("Tags")},
			{p.Limit(1).Count("Tags")},
			{p.Where("bad = ?", 1).Count("Tags")},
			{{}},
		} {
			if _, err := orm.ProjectWith[report](ctx, q, c...); err == nil {
				t.Fatal("invalid projection", c)
			}
		}
		if _, err := orm.ProjectWith[report](ctx, q.WithTags(), good); err == nil {
			t.Fatal("silently dropped eager load")
		}
		if _, err := orm.ProjectWith[string](ctx, q); err == nil {
			t.Fatal("non-struct report")
		}
		if _, err := orm.ProjectWith[struct{}](ctx, q); err == nil {
			t.Fatal("empty report")
		}
		if _, err := orm.ProjectWith[report](ctx, a.Query(db.Shard("unknown")), good); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	})
}

// TestPivotReport checks policy arguments at all three levels on every placeholder dialect.
func TestPivotReport(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			for _, statement := range []string{
				"CREATE TEMPORARY TABLE accounts(id BIGINT PRIMARY KEY,tenant_id BIGINT,name VARCHAR(30),version BIGINT,deleted_at TIMESTAMP NULL)",
				"CREATE TEMPORARY TABLE tags(id VARCHAR(30) PRIMARY KEY,tenant_id BIGINT,label VARCHAR(30))",
				"CREATE TEMPORARY TABLE memberships(account_id BIGINT,tag_id VARCHAR(30),PRIMARY KEY(account_id,tag_id))",
				"INSERT INTO accounts VALUES(1,1,'first',1,NULL),(2,1,'second',1,NULL),(3,2,'hidden',1,NULL),(4,1,'gone',1,CURRENT_TIMESTAMP)",
				"INSERT INTO tags VALUES('a',1,'active'),('b',2,'active'),('c',1,'active')",
				"INSERT INTO memberships VALUES(1,'a'),(1,'b'),(1,'c'),(2,'b')",
			} {
				if _, err := pool.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			a := catalog.Account{}
			type report struct{ ID, Tags int64 }
			for _, key := range []string{"a", "b", "c"} {
				db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(ctx context.Context, r orm.Route) ([]orm.Constraint, error) {
					if r.Table == "memberships" {
						return []orm.Constraint{{Column: "tag_id", Value: key}}, nil
					}
					return tenantPolicy(ctx, r)
				}}).Shard("1")
				page := a.Query(db).Where("id > ?", 0).OrderBy("id")
				got, err := orm.ProjectWith[report](ctx, page, a.WithTags().Where("label = ?", "active").Count("Tags"))
				var r report
				if scanned, scanErr := page.Report(&r).WithCount(a.WithTags().Where("label = ?", "active"), &r.Tags).All(ctx); scanErr != nil || !reflect.DeepEqual(scanned, got) {
					t.Fatal(key, scanned, scanErr)
				}
				want := int64(0)
				if key != "b" {
					want = 1
				}
				if err != nil || !reflect.DeepEqual(got, []report{{1, want}, {2, 0}}) {
					t.Fatal(key, got, err)
				}
			}
		})
	}
}
