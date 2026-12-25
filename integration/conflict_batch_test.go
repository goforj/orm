package integration_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/go-sql-driver/mysql"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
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

// hiddenConflict distinguishes a rejected conflict target from an unrelated failure.
// MySQL cannot see the hidden key in its locked lookup, so the insert hits the unique index.
func hiddenConflict(dialect orm.Dialect, err error) bool {
	if dialect != orm.MySQL {
		return errors.Is(err, orm.ErrScope)
	}
	var duplicate *mysql.MySQLError
	return errors.As(err, &duplicate) && duplicate.Number == 1062
}

// TestIgnoreVisibility ensures an existing hidden key cannot authorize a batch.
func TestIgnoreVisibility(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		ctx := t.Context()
		for _, stmt := range []string{
			"INSERT INTO tags VALUES('hidden',2,'x')",
			"INSERT INTO accounts(tenant_id,name,deleted_at) VALUES(1,'gone',CURRENT_TIMESTAMP)",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		tags := catalog.Tag{}.Query(db)
		for _, row := range []catalog.Tag{{ID: "hidden", TenantID: 1}, {ID: "foreign", TenantID: 2}} {
			err := tags.MySQLBatchConflicts().InsertOrIgnore(ctx, []catalog.Tag{{ID: "first", TenantID: 1}, row})
			if row.ID == "hidden" {
				if !hiddenConflict(dialect, err) {
					t.Fatal(row.ID, err)
				}
			} else if !errors.Is(err, orm.ErrScope) {
				t.Fatal(row.ID, err)
			}
			var name string
			if err := pool.QueryRow("SELECT label FROM tags WHERE tenant_id=2 AND id='hidden'").Scan(&name); err != nil || name != "x" {
				t.Fatal(name, err)
			}
			if n, err := tags.Count(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		if err := (catalog.Account{}).Query(db).InsertOrIgnore(ctx, []catalog.Account{{Name: "gone", TenantID: 1}}, "tenant_id", "name"); !hiddenConflict(dialect, err) {
			t.Fatal(err)
		}
		if got, err := db.Query[catalog.Account]().OnlyDeleted().First(ctx); err != nil || got.Name != "gone" || got.Version != 1 {
			t.Fatal(got, err)
		}
	})
}

// TestSQLiteBatchUpsert preserves row order and rolls back earlier replacements after a trigger skips a row.
func TestSQLiteBatchUpsert(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	ctx := t.Context()
	q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	rows := []dashboard.Monitor{{Name: "shared", LastStatus: "first"}, {Name: "shared", LastStatus: "last"}}
	if err := q.UpsertMany(ctx, rows, "name", "last_status"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("CREATE TRIGGER skip_monitor BEFORE INSERT ON monitors WHEN NEW.name = 'skip' BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	rows[1].Name = "skip"
	if err := q.UpsertMany(ctx, rows, "name", "last_status"); !errors.Is(err, orm.ErrScope) {
		t.Fatalf("skipped row returned %v", err)
	}
	if got, err := q.All(ctx); err != nil || len(got) != 1 || got[0].LastStatus != "last" {
		t.Fatal(got, err)
	}
	if err := orm.Open(pool, orm.Config{Dialect: orm.SQLite}).Transaction(ctx, func(tx orm.DB) error {
		return tx.Prepared(1, func(cached orm.DB) error {
			rows[1].Name = "shared"
			for range 2 {
				if err := rows[0].Query(cached).UpsertMany(ctx, rows, "name", "last_status"); err != nil {
					return err
				}
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("DROP TABLE monitors"); err != nil {
		t.Fatal(err)
	}
	if err := q.UpsertMany(ctx, rows, "name", "last_status"); err == nil {
		t.Fatal("missing table accepted")
	}
}
