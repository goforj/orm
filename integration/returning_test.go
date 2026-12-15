package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
	"goforj.dev/orm/plugins/dberrors"
)

// TestReturningRoute requires one writer resolution and a single table mapping per insert.
func TestReturningRoute(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			writer := poolFor(t, dialect)
			reader := poolFor(t, dialect)
			key := generatedKey(dialect)
			if _, err := writer.Exec("CREATE TEMPORARY TABLE east_accounts(id " + key + ",tenant_id BIGINT,name VARCHAR(40),version BIGINT DEFAULT 17,deleted_at TIMESTAMP NULL)"); err != nil {
				t.Fatal(err)
			}
			var routes, maps int
			var events []bool
			veto := errors.New("veto")
			deny, hidden := false, false
			cfg := orm.Config{Dialect: dialect, Resolve: func(_ context.Context, r orm.Route) (*sql.DB, error) {
				routes++
				if r.Table != "accounts" || r.Shard != "east" {
					return nil, orm.ErrScope
				}
				if !r.Write {
					return reader, nil
				}
				return writer, nil
			}, Table: func(shard, name string) (string, error) { maps++; return shard + "_" + name, nil },
				Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
					tenant := 1
					if hidden && !r.Write {
						tenant = 2
					}
					return []orm.Constraint{{Column: "tenant_id", Value: tenant}}, nil
				}, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error {
					if e.Operation != "create" || e.Rows != 1 || e.Shard != "east" {
						t.Fatal(e)
					}
					if deny {
						return veto
					}
					return nil
				}}, Observers: []orm.Observer{func(ctx context.Context, e orm.Event) (context.Context, func(orm.Event, time.Duration, bool)) {
					return ctx, func(end orm.Event, _ time.Duration, ok bool) {
						if e.Table != end.Table || !end.Write || end.Shard != "east" {
							t.Fatal(e, end)
						}
						events = append(events, ok)
					}
				}}}
			row := catalog.Account{TenantID: 1, Name: "edge"}
			q := row.Query(orm.Open(nil, cfg).Shard("east"))
			got, err := q.InsertReturning(ctx, row, "version")
			if err != nil || got.ID == 0 || got.Version != 17 || routes != 1 || maps != 1 || row.ID != 0 {
				t.Fatal(got, err, routes, maps)
			}
			deny = true
			if got, err := q.InsertReturning(ctx, row); !errors.Is(err, veto) || got.ID != 0 {
				t.Fatal(got, err)
			}
			deny, hidden = false, true
			if got, err := q.InsertReturning(ctx, row); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
				t.Fatal(got, err)
			}
			if !slices.Equal(events, []bool{true, false, false}) || routes != 3 || maps != 3 {
				t.Fatal(events, routes, maps)
			}
			var n int
			if err := writer.QueryRow("SELECT count(*) FROM east_accounts").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if _, err := q.InsertReturning(ctx, row, "name"); err == nil {
				t.Fatal("invalid default")
			}
		})
	}
}

// TestRelatedCreate keeps the owner check, child insert and hook veto in one transaction.
func TestRelatedCreate(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'edge',true,'up'),(2,'hidden',false,'up')"); err != nil {
				t.Fatal(err)
			}
			var routes int
			deny := false
			veto := errors.New("refuse graph")
			cfg := orm.Config{Dialect: dialect, Resolve: func(_ context.Context, r orm.Route) (*sql.DB, error) {
				routes++
				if r.Table != "monitors" || !r.Write || r.Shard != "east" {
					return nil, orm.ErrScope
				}
				return pool, nil
			}, Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
				if r.Table == "monitors" {
					return []orm.Constraint{{Column: "enabled", Value: true}}, nil
				}
				return nil, nil
			}, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error {
				if deny && e.Operation == "create_related" {
					return veto
				}
				return nil
			}}}
			m := dashboard.Monitor{}
			q := m.Query(orm.Open(nil, cfg).Shard("east"))
			path := m.WithChecks()
			check, err := orm.InsertRelated(ctx, q, 1, path, dashboard.Check{Status: "down"})
			if err != nil || check.ID == 0 || check.MonitorID != 1 || routes != 1 {
				t.Fatal(check, err, routes)
			}
			if _, err := orm.InsertRelated(ctx, q, 2, path, dashboard.Check{}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal(err)
			}
			if _, err := orm.InsertRelated(ctx, q, 1, path, dashboard.Check{MonitorID: 3}); !errors.Is(err, orm.ErrScope) {
				t.Fatal(err)
			}
			deny = true
			if got, err := orm.InsertRelated(ctx, q, 1, path, dashboard.Check{}); !errors.Is(err, veto) || got.ID != 0 {
				t.Fatal(got, err)
			}
			var n int
			if err := pool.QueryRow("SELECT count(*) FROM checks").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			for _, invalid := range []orm.Path[dashboard.Monitor, dashboard.Check]{{}, path.Limit(1), path.Where("id > ?", 0), path.Where("id = ?", 1), path.Where("status = ?", false)} {
				if _, err := orm.InsertRelated(ctx, q, 1, invalid, dashboard.Check{}); err == nil || errors.Is(err, veto) {
					t.Fatal(err)
				}
			}
			if _, err := orm.InsertRelated(ctx, q.Limit(1), 1, path, dashboard.Check{}); err == nil {
				t.Fatal("ignored owner limit")
			}
		})
	}
}

// TestRelatedKeys covers nullable references and polymorphic discriminator conflicts.
func TestRelatedKeys(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		_, db := catalogFor(t, dialect)
		a := catalog.Account{}
		q := a.Query(db)
		owner, err := q.InsertReturning(ctx, catalog.Account{TenantID: 1, Name: "one"}, "version")
		if err != nil {
			t.Fatal(err)
		}
		p, err := orm.InsertRelated(ctx, q, owner.ID, a.WithProfile(), catalog.Profile{TenantID: 1})
		if err != nil || p.AccountID == nil || *p.AccountID != owner.ID {
			t.Fatal(p, err)
		}
		tag := catalog.Tag{ID: "key", Label: "blue", TenantID: 1}
		if got, err := tag.Query(db).InsertReturning(ctx, tag); err != nil || got != tag {
			t.Fatal(got, err)
		}
		if _, err := orm.InsertRelated(ctx, q, owner.ID, a.WithTags(), tag); err == nil {
			t.Fatal("pivot creation")
		}
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO checks VALUES(1,1,'up')"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("CREATE TEMPORARY TABLE notes(id " + generatedKey(dialect) + ",owner_id BIGINT,owner_kind VARCHAR(40),body TEXT)"); err != nil {
			t.Fatal(err)
		}
		c := dashboard.Check{}
		checks := c.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		note, err := orm.InsertRelated(ctx, checks, 1, c.WithNotes(), dashboard.Note{Body: "investigate"})
		if err != nil || note.OwnerKind != "check" || note.OwnerID != 1 {
			t.Fatal(note, err)
		}
		if _, err := orm.InsertRelated(ctx, checks, 1, c.WithNotes(), dashboard.Note{OwnerKind: "monitor"}); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	})
}

// TestStoredKeys checks compound identity, a generated default, and post-insert trigger values.
func TestStoredKeys(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)
	if _, err := pool.Exec("CREATE TRIGGER revision AFTER INSERT ON accounts BEGIN UPDATE accounts SET version=42 WHERE id=NEW.id; END"); err != nil {
		t.Fatal(err)
	}
	a := catalog.Account{TenantID: 1, Name: "edge"}
	got, err := a.Query(db).InsertReturning(ctx, a, "version")
	if err != nil || got.Version != 42 {
		t.Fatal(got, err)
	}
	link := catalog.Membership{AccountID: got.ID, TagID: "ops"}
	if saved, err := link.Query(db).InsertReturning(ctx, link); err != nil || saved != link {
		t.Fatal(saved, err)
	}
	if _, err := link.Query(db).InsertReturning(ctx, link); dberrors.Classify(err) != dberrors.Duplicate {
		t.Fatal(err)
	}
	if _, err := a.Query(db).WhereID(1).InsertReturning(ctx, a); err == nil {
		t.Fatal("filtered insert")
	}
	if _, err := orm.InsertRelated(ctx, a.Query(db), got.ID, a.WithProfile(), catalog.Profile{TenantID: 2}); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
}

// TestOwnerWritePolicy rejects a readable owner when the writer scope excludes it.
func TestOwnerWritePolicy(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'edge',true,'up')"); err != nil {
			t.Fatal(err)
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
			if r.Table == "monitors" && r.Write {
				return nil, orm.ErrScope
			}
			return nil, nil
		}})
		m := dashboard.Monitor{}
		if _, err := orm.InsertRelated(ctx, m.Query(db), 1, m.WithChecks(), dashboard.Check{}); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		var absent *dashboard.MonitorQuery
		if _, err := orm.InsertRelated(ctx, absent, 1, m.WithChecks(), dashboard.Check{}); err == nil {
			t.Fatal("missing owner")
		}
	})
}

// TestReturningHooks ensures a rejected readback cannot publish a pending row.
func TestReturningHooks(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		model := orm.Model[returningRow]{Name: "checks", Columns: []string{"id", "monitor_id", "status"}, ID: func(r *returningRow) *int64 { return &r.ID }, Values: func(r *returningRow, v []any) { v[0], v[1] = r.MonitorID, r.Status }, Bind: func(r *returningRow, v []any) { v[0], v[1], v[2] = &r.ID, &r.MonitorID, &r.Status }}
		q := model.Query(db)
		if got, err := q.InsertReturning(ctx, returningRow{Status: "reject"}); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
			t.Fatal(got, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if got, err := q.InsertReturning(ctx, returningRow{Status: "ok"}); err != nil || got.Status != "ok!" {
			t.Fatal(got, err)
		}
		if _, err := pool.Exec("CREATE UNIQUE INDEX uq_checks_monitor ON checks(monitor_id)"); err != nil {
			t.Fatal(err)
		}
		write := q.OnConflict(orm.BindColumn[returningRow, int64](&model, 1)).Replace(orm.BindColumn[returningRow, string](&model, 2))
		if got, err := write.UpsertReturning(ctx, returningRow{Status: "reject"}); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
			t.Fatal(got, err)
		}
		if got, err := q.First(ctx); err != nil || got.Status != "ok!" {
			t.Fatal(got, err)
		}
		if got, err := write.UpsertReturning(ctx, returningRow{Status: "changed"}); err != nil || got.Status != "changed!" {
			t.Fatal(got, err)
		}
	})
}

type returningRow struct {
	ID, MonitorID int64
	Status        string
}

// AfterFind exercises the same read transformation and veto as a normal model load.
func (r *returningRow) AfterFind(context.Context, orm.DB) error {
	if r.Status == "reject" {
		return orm.ErrScope
	}
	r.Status += "!"
	return nil
}
