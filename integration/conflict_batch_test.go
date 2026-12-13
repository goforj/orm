package integration_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/goforj/orm"
	"github.com/goforj/orm/dashboard"
	"github.com/goforj/orm/integration/catalog"
)

// TestConflictBatches compares insert counts, idempotence and rollback with the same records on every dialect.
func TestConflictBatches(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := tagTables(t, dialect)
			ctx := t.Context()
			var seen orm.Event
			cfg := orm.Config{Dialect: dialect, Hooks: orm.Hooks{After: func(_ context.Context, _ orm.DB, e orm.Event) error { seen = e; return nil }}}
			db := orm.Open(pool, cfg)
			q := catalog.Tag{}.Query(db)
			batch := q.MySQLBatchConflicts()
			a := catalog.Tag{ID: "same", TenantID: 1, Label: "first"}
			b := a
			b.Label = "last"
			if err := batch.InsertOrIgnore(ctx, []catalog.Tag{a, b}); err != nil || seen.Rows != 1 || seen.Operation != "insert_or_ignore" {
				t.Fatal(seen, err)
			}
			if err := batch.InsertOrIgnore(ctx, []catalog.Tag{b}); err != nil || seen.Rows != 0 {
				t.Fatal(seen, err)
			}
			if got, err := q.ByID(ctx, a.ID); err != nil || got != a {
				t.Fatal(got, err)
			}
			conflict := orm.Conflict{Columns: []string{"id"}, Update: []string{"label"}}
			if err := batch.Upsert(ctx, []catalog.Tag{a, b, b}, conflict); err != nil || seen.Rows != 3 {
				t.Fatal(seen, err)
			}
			if got, err := q.ByID(ctx, a.ID); err != nil || got != b {
				t.Fatal(got, err)
			}
			pairs := catalog.Membership{}.Query(db)
			links := []catalog.Membership{{AccountID: 1, TagID: "a"}, {AccountID: 1, TagID: "a"}, {AccountID: 2, TagID: "a"}}
			if err := pairs.MySQLBatchConflicts().InsertOrIgnore(ctx, links); err != nil || seen.Rows != 2 {
				t.Fatal(seen, err)
			}
			if err := batch.InsertOrIgnore(ctx, nil); err != nil {
				t.Fatal(err)
			}
			for _, target := range [][]string{{"missing"}, {"id", "id"}, {"label"}} {
				if err := batch.InsertOrIgnore(ctx, []catalog.Tag{a}, target...); err == nil {
					t.Fatal("accepted invalid index", target)
				}
			}
			if err := q.WhereID("same").InsertOrIgnore(ctx, []catalog.Tag{a}); err == nil {
				t.Fatal("accepted filtered insert")
			}
			if err := (dashboard.Monitor{}).Query(db).InsertOrIgnore(ctx, []dashboard.Monitor{{Name: "missing"}}); err == nil {
				t.Fatal("accepted generated conflict key")
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if err := batch.InsertOrIgnore(canceled, []catalog.Tag{a}); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			rows := make([]catalog.Tag, 501)
			for i := range rows {
				rows[i] = catalog.Tag{ID: fmt.Sprintf("row%d", i), Label: "new"}
			}
			rows[500].ID = ""
			if err := batch.InsertOrIgnore(ctx, rows); err == nil {
				t.Fatal("expected invalid key in last chunk")
			}
			if err := batch.Upsert(ctx, rows, conflict); err == nil {
				t.Fatal("expected invalid key in last chunk")
			}
			if total, err := q.Count(ctx); err != nil || total != 1 {
				t.Fatal("partial rollback", total, err)
			}
			if _, err := pool.Exec("CREATE UNIQUE INDEX unique_label ON tags(label)"); err != nil {
				t.Fatal(err)
			}
			wrong := []catalog.Tag{{ID: "other", Label: "other"}, {ID: "collision", Label: "last"}}
			if err := batch.InsertOrIgnore(ctx, wrong); err == nil {
				t.Fatal("ignored competing unique key")
			}
			if err := batch.Upsert(ctx, wrong, conflict); err == nil {
				t.Fatal("redirected replacement")
			}
			if total, err := q.Count(ctx); err != nil || total != 1 {
				t.Fatal(total, err)
			}
			veto := errors.New("stop")
			cfg.Hooks.After = func(context.Context, orm.DB, orm.Event) error { return veto }
			if err := a.Query(orm.Open(pool, cfg)).InsertOrIgnore(ctx, wrong[:1]); !errors.Is(err, veto) {
				t.Fatal(err)
			}
			if total, err := q.Count(ctx); err != nil || total != 1 {
				t.Fatal(total, err)
			}
		})
	}
}

// TestIgnoreVisibility ensures an existing hidden key cannot authorize a batch.
func TestIgnoreVisibility(t *testing.T) {
	pool, db := catalogDB(t)
	ctx := t.Context()
	if _, err := pool.Exec("INSERT INTO tags VALUES('hidden',2,'x'); INSERT INTO accounts(tenant_id,name,deleted_at) VALUES(1,'gone',CURRENT_TIMESTAMP)"); err != nil {
		t.Fatal(err)
	}
	tags := catalog.Tag{}.Query(db)
	for _, row := range []catalog.Tag{{ID: "hidden", TenantID: 1}, {ID: "foreign", TenantID: 2}} {
		if err := tags.MySQLBatchConflicts().InsertOrIgnore(ctx, []catalog.Tag{{ID: "first", TenantID: 1}, row}); !errors.Is(err, orm.ErrScope) {
			t.Fatal(row.ID, err)
		}
		if n, err := tags.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	if err := (catalog.Account{}).Query(db).InsertOrIgnore(ctx, []catalog.Account{{Name: "gone", TenantID: 1}}, "tenant_id", "name"); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
}
