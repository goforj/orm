package integration_test

import (
	"context"
	"errors"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestUpsertReturning verifies exact-key reloads on both branches, including MySQL's locked update.
func TestUpsertReturning(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := tagTables(t, dialect)
			calls := 0
			cfg := orm.Config{Dialect: dialect, Table: func(_, name string) (string, error) {
				calls++
				return name, nil
			}}
			row := dashboard.Monitor{Name: "edge", Enabled: true, LastStatus: "up"}
			q := row.Query(orm.Open(pool, cfg))
			m := row.Columns()
			key := orm.OnConflict(m.Name).Replace(m.Enabled)
			first, err := q.UpsertReturning(ctx, row, key)
			if err != nil || first.ID == 0 || !first.Enabled || calls != 1 {
				t.Fatal(first, calls, err)
			}
			row.Enabled, row.LastStatus = false, "ignored"
			got, err := q.UpsertReturning(ctx, row, key)
			if err != nil || got.ID != first.ID || got.Enabled || got.LastStatus != "up" || calls != 2 {
				t.Fatal(got, calls, err)
			}
			if got, err := q.UpsertReturning(ctx, first, key); err == nil || got.ID != 0 {
				t.Fatal(got, err)
			}
			cfg.Table = nil
			cfg.Policy = func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
				if r.Write {
					return nil, nil
				}
				return []orm.Constraint{{Column: "enabled", Value: false}}, nil
			}
			row.Enabled = true
			if got, err := row.Query(orm.Open(pool, cfg)).UpsertReturning(ctx, row, key); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
				t.Fatal(got, err)
			}
			cfg.Policy = nil
			veto := errors.New("reject")
			cfg.Hooks.After = func(_ context.Context, _ orm.DB, e orm.Event) error {
				if e.Rows != 1 || !e.Write || e.Operation != "upsert" {
					t.Fatal(e)
				}
				return veto
			}
			if got, err := row.Query(orm.Open(pool, cfg)).UpsertReturning(ctx, row, key); !errors.Is(err, veto) || got.ID != 0 {
				t.Fatal(got, err)
			}
			if got, err := q.ByID(ctx, first.ID); err != nil || got.Enabled {
				t.Fatal("rejected write persisted", got, err)
			}
			tags := catalog.Tag{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).MySQLBatchConflicts()
			tag := catalog.Tag{ID: "a", TenantID: 1, Label: "red"}
			if got, err := tags.UpsertReturning(ctx, tag, orm.OnConflict(tag.Columns().ID).Replace(tag.Columns().Label)); err != nil || got != tag {
				t.Fatal(got, err)
			}
		})
	}
}

// TestUpsertReturningVisibility protects composite targets and their tombstones during replacement.
func TestUpsertReturningVisibility(t *testing.T) {
	ctx := t.Context()
	_, db := catalogDB(t)
	q := catalog.Account{}.Query(db)
	aCols := catalog.Account{}.Columns()
	key := orm.OnConflict(aCols.TenantID, aCols.Name).Replace(aCols.Version)
	a := catalog.Account{TenantID: 1, Name: "edge", Version: 1}
	saved, err := q.UpsertReturning(ctx, a, key)
	if err != nil || saved.ID == 0 {
		t.Fatal(saved, err)
	}
	a.Version++
	if got, err := q.UpsertReturning(ctx, a, key); err != nil || got.ID != saved.ID || got.Version != 2 {
		t.Fatal(got, err)
	}
	if _, err := q.WhereID(saved.ID).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := q.UpsertReturning(ctx, a, key); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
		t.Fatal(got, err)
	}
}
