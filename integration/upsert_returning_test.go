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
			for _, invalid := range []orm.Replacement[dashboard.Monitor]{
				{}, q.OnConflict(nil).Replace(m.Enabled), q.OnConflict(m.Name).Replace(nil),
				q.WhereID(7).OnConflict(m.Name).Replace(m.Enabled),
			} {
				if err := invalid.Upsert(ctx, []dashboard.Monitor{row}); err == nil {
					t.Fatal("invalid conflict batch accepted")
				}
				if _, err := invalid.UpsertReturning(ctx, row); err == nil {
					t.Fatal("invalid replacement accepted")
				}
			}
			for _, target := range []orm.ConflictTarget[dashboard.Monitor]{{}, q.OnConflict(nil), q.WhereID(1).OnConflict(m.Name)} {
				if err := target.InsertOrIgnore(ctx, []dashboard.Monitor{row}); err == nil {
					t.Fatal("accepted invalid insert target")
				}
				if _, err := target.FindOrCreate(ctx, row); err == nil {
					t.Fatal("accepted invalid lookup target")
				}
			}
			write := q.OnConflict(m.Name).Replace(m.Enabled)
			first, err := write.UpsertReturning(ctx, row)
			if err != nil || first.ID == 0 || !first.Enabled || calls != 1 {
				t.Fatal(first, calls, err)
			}
			row.Enabled, row.LastStatus = false, "ignored"
			got, err := write.UpsertReturning(ctx, row)
			if err != nil || got.ID != first.ID || got.Enabled || got.LastStatus != "up" || calls != 2 {
				t.Fatal(got, calls, err)
			}
			if got, err := write.UpsertReturning(ctx, first); err == nil || got.ID != 0 {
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
			if got, err := row.Query(orm.Open(pool, cfg)).OnConflict(m.Name).Replace(m.Enabled).UpsertReturning(ctx, row); !errors.Is(err, orm.ErrScope) || got.ID != 0 {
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
			if got, err := row.Query(orm.Open(pool, cfg)).OnConflict(m.Name).Replace(m.Enabled).UpsertReturning(ctx, row); !errors.Is(err, veto) || got.ID != 0 {
				t.Fatal(got, err)
			}
			if got, err := q.ByID(ctx, first.ID); err != nil || got.Enabled {
				t.Fatal("rejected write persisted", got, err)
			}
			tags := catalog.Tag{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).MySQLBatchConflicts()
			tag := catalog.Tag{ID: "a", TenantID: 1, Label: "red"}
			if got, err := tags.OnConflict(tag.Columns().ID).Replace(tag.Columns().Label).UpsertReturning(ctx, tag); err != nil || got != tag {
				t.Fatal(got, err)
			}
		})
	}
}

// TestUpsertReturningVisibility protects composite targets and their tombstones during replacement.
func TestUpsertReturningVisibility(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		_, db := catalogFor(t, dialect)
		q := catalog.Account{}.Query(db)
		aCols := catalog.Account{}.Columns()
		write := q.OnConflict(aCols.TenantID, aCols.Name).Replace(aCols.Version)
		a := catalog.Account{TenantID: 1, Name: "edge", Version: 1}
		saved, err := write.UpsertReturning(ctx, a)
		if err != nil || saved.ID == 0 {
			t.Fatal(saved, err)
		}
		a.Version++
		if got, err := write.UpsertReturning(ctx, a); err != nil || got.ID != saved.ID || got.Version != 2 {
			t.Fatal(got, err)
		}
		if _, err := q.WhereID(saved.ID).Delete(ctx); err != nil {
			t.Fatal(err)
		}
		a.Version++
		if got, err := write.UpsertReturning(ctx, a); !hiddenConflict(dialect, err) || got.ID != 0 {
			t.Fatal(got, err)
		}
		if stored, err := q.OnlyDeleted().ByID(ctx, saved.ID); err != nil || stored.Version != 2 {
			t.Fatal(stored, err)
		}
	})
}
