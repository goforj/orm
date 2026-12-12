package integration_test

import (
	"context"
	"errors"
	"testing"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
	"github.com/goforj/orm/native/integration/catalog"
)

// TestFindOrCreate checks generated IDs, competing indexes, policy and transaction rollback.
func TestFindOrCreate(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := tagTables(t, dialect)
			if _, err := pool.Exec("CREATE UNIQUE INDEX unique_owner ON monitors(owner_id)"); err != nil {
				t.Fatal(err)
			}
			cfg := native.Config{Dialect: dialect}
			m := dashboard.Monitor{Name: "edge", Enabled: true}
			q := m.Query(native.Open(pool, cfg))
			id := int64(4)
			m.OwnerID = &id
			first, err := q.FindOrCreate(ctx, m, "name")
			if err != nil || first.ID == 0 || !first.Enabled {
				t.Fatal(first, err)
			}
			m.Enabled = false
			m.OwnerID = nil
			got, err := q.FindOrCreate(ctx, m, "name")
			if err != nil || got.ID != first.ID || !got.Enabled || got.OwnerID == nil || *got.OwnerID != 4 {
				t.Fatal(got, err)
			}
			for _, key := range [][]string{nil, {"name", "name"}, {"id"}, {"unknown"}, {"owner_id"}, {"enabled"}} {
				if _, err := q.FindOrCreate(ctx, m, key...); err == nil {
					t.Fatal(key)
				}
			}
			if _, err := q.WhereID(1).FindOrCreate(ctx, m, "name"); err == nil {
				t.Fatal("filtered scope")
			}
			if _, err := q.FindOrCreate(ctx, first, "name"); err == nil {
				t.Fatal("explicit generated ID")
			}
			if _, err := q.FindOrCreate(ctx, dashboard.Monitor{Name: "collision", OwnerID: &id}, "name"); err == nil {
				t.Fatal("wrong index")
			}
			veto := errors.New("veto")
			cfg.Hooks.After = func(_ context.Context, _ native.DB, e native.Event) error {
				if e.Operation != "find_or_create" || e.Rows != 1 || !e.Write {
					t.Fatalf("%+v", e)
				}
				return veto
			}
			if row, err := m.Query(native.Open(pool, cfg)).FindOrCreate(ctx, dashboard.Monitor{Name: "rollback"}, "name"); !errors.Is(err, veto) || row.ID != 0 {
				t.Fatal(row, err)
			}
			cfg.Hooks = native.Hooks{}
			cfg.Policy = func(_ context.Context, r native.Route) ([]native.Constraint, error) {
				return []native.Constraint{{Column: "enabled", Value: r.Write}}, nil
			}
			restricted := m.Query(native.Open(pool, cfg))
			if _, err := restricted.FindOrCreate(ctx, m, "name"); !errors.Is(err, native.ErrScope) {
				t.Fatal(err)
			}
			if _, err := restricted.FindOrCreate(ctx, dashboard.Monitor{Name: "hidden", Enabled: true}, "name"); !errors.Is(err, native.ErrScope) {
				t.Fatal(err)
			}
			if n, err := q.Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			calls := 0
			cfg.Policy = nil
			cfg.Table = func(_, name string) (string, error) { calls++; return name, nil }
			update := m.Query(native.Open(pool, cfg))
			if err := update.UpsertMany(ctx, []dashboard.Monitor{m}, "name", "enabled"); err != nil || calls != 1 {
				t.Fatal(calls, err)
			}
			if got, err := q.ByID(ctx, first.ID); err != nil || got.Enabled {
				t.Fatal(got, err)
			}
			cfg.Table = nil
			cfg.Policy = tenantPolicy
			tags := catalog.Tag{}.Query(native.Open(pool, cfg).Shard("1"))
			tag := catalog.Tag{ID: "a", TenantID: 1, Label: "red"}
			if got, err := tags.FindOrCreate(ctx, tag, "id"); err != nil || got != tag {
				t.Fatal(got, err)
			}
		})
	}
}

// TestFindOrCreateDeleted keeps a tombstone from being returned or silently restored.
func TestFindOrCreateDeleted(t *testing.T) {
	ctx := t.Context()
	_, db := catalogDB(t)
	a := catalog.Account{TenantID: 1, Name: "edge"}
	q := a.Query(db)
	row, err := q.FindOrCreate(ctx, a, "tenant_id", "name")
	if err != nil || row.ID == 0 {
		t.Fatal(row, err)
	}
	if _, err := q.WhereID(row.ID).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := q.FindOrCreate(ctx, a, "tenant_id", "name"); !errors.Is(err, native.ErrScope) || got.ID != 0 {
		t.Fatal(got, err)
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestConflictBindings checks binary keys, model callbacks and single-table resolution.
func TestConflictBindings(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, native.SQLite)
	if _, err := pool.Exec("CREATE TABLE entries(id INTEGER PRIMARY KEY,token BLOB UNIQUE)"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	db := native.Open(pool, native.Config{Dialect: native.SQLite, Table: func(_, name string) (string, error) { calls++; return name, nil }})
	if _, err := records.Query(db).FindOrCreate(ctx, record{}, "monitor_id"); err == nil {
		t.Fatal("ignored create hook")
	}
	m := native.Model[cursorRecord]{Name: "entries", Columns: []string{"id", "token"}, ID: func(r *cursorRecord) *int64 { return &r.ID },
		Bind:   func(r *cursorRecord, d []any) { d[0], d[1] = &r.ID, &r.Status },
		Values: func(r *cursorRecord, d []any) { d[0] = []byte(r.Status) }}
	q := m.Query(db)
	got, err := q.FindOrCreate(ctx, cursorRecord{Status: "key"}, "token")
	if err != nil || got.ID != 1 || got.Status != "z" || calls != 1 {
		t.Fatal(got, calls, err)
	}
	m.Values = func(_ *cursorRecord, d []any) { d[0] = []byte(nil) }
	if _, err := q.FindOrCreate(ctx, cursorRecord{}, "token"); err == nil {
		t.Fatal("nil binary key")
	}
}
