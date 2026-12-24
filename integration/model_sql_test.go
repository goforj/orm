package integration_test

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/examples/analytics"
	"goforj.dev/orm/integration/examples/modelsql"
	"goforj.dev/orm/integration/sqlc/reports"
)

// modelSQLFixture puts same-named tags in two tenants to exercise both join conditions.
func modelSQLFixture(t testing.TB) (*sql.DB, orm.DB) {
	t.Helper()
	pool, _ := catalogDB(t)
	_, err := pool.Exec(`
		INSERT INTO accounts(id,tenant_id,name) VALUES (1,7,'Acme'),(2,8,'Other');
		INSERT INTO tags(id,tenant_id,label) VALUES ('first',7,'gold'),('second',8,'gold');
		INSERT INTO memberships VALUES (1,'first'),(1,'second'),(2,'second');`)
	if err != nil {
		t.Fatal(err)
	}
	return pool, orm.Open(pool, orm.Config{Dialect: orm.SQLite})
}

// TestModelSQL checks model reuse, a custom result and transaction visibility.
func TestModelSQL(t *testing.T) {
	ctx := t.Context()
	_, db := modelSQLFixture(t)
	accounts := db.Query[modelsql.Account]()
	row, err := accounts.ByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	tagged, err := accounts.Tagged(ctx, 7, "gold")
	if err != nil || len(tagged) != 1 || tagged[0] != row {
		t.Fatal(tagged, err)
	}
	summary, err := accounts.Summary(ctx, modelsql.AccountSummaryParams{ID: row.ID, TenantID: row.TenantID})
	if err != nil || summary.Name != "Acme" || summary.TagCount != 1 {
		t.Fatal(summary, err)
	}
	t.Logf("%s has %d matching tag", summary.Name, summary.TagCount)
	if _, err := accounts.Summary(ctx, modelsql.AccountSummaryParams{ID: 1, TenantID: 8}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	discard := errors.New("discard")
	a := modelsql.Account{TenantID: 7, Name: "New"}
	err = db.Transaction(ctx, func(tx orm.DB) error {
		q := tx.Query[modelsql.Account]()
		if err := q.Insert(ctx, &a); err != nil {
			return err
		}
		got, err := q.Summary(ctx, modelsql.AccountSummaryParams{ID: a.ID, TenantID: a.TenantID})
		if err != nil {
			return err
		}
		if got.Name != a.Name || got.TagCount != 0 {
			return errors.New("uncommitted account mismatch")
		}
		return discard
	})
	if !errors.Is(err, discard) {
		t.Fatal(err)
	}
	if _, err := accounts.ByID(ctx, a.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

// TestModelSQLScope prevents a handwritten statement from silently dropping a constraint.
func TestModelSQLScope(t *testing.T) {
	pool, db := modelSQLFixture(t)
	ctx := t.Context()
	q := db.Query[modelsql.Account]()
	for _, modified := range []modelsql.AccountQuery{
		q.Filter(modelsql.Accounts().ID.Eq(2)), q.Limit(1), q.OnlyDeleted(), q.Sort(modelsql.Accounts().ID.Desc()),
	} {
		if _, err := modified.Tagged(ctx, 7, "gold"); err == nil {
			t.Fatal("ignored builder state")
		}
	}
	scoped := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy})
	if _, err := scoped.Query[modelsql.Account]().Summary(ctx, modelsql.AccountSummaryParams{ID: 1, TenantID: 7}); !errors.Is(err, orm.ErrScope) {
		t.Fatal(err)
	}
}

// summarySource keeps the direct SQL benchmarks on the same query as sqlc.
//
//go:embed sqlc/reports.sql
var summarySource string

// BenchmarkModelSQL compares the same summary and connection with and without an outer transaction.
func BenchmarkModelSQL(b *testing.B) {
	pool, db := modelSQLFixture(b)
	ctx := b.Context()
	for _, mode := range []string{"pool", "tx"} {
		var conn reports.DBTX = pool
		report := reports.New(pool)
		session := db
		if mode == "tx" {
			tx, err := pool.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			conn = tx
			report = report.WithTx(tx)
			session = db.BindTx(tx)
		}
		q := session.Query[modelsql.Account]()
		text, _, _ := strings.Cut(summarySource, ";")
		b.Run(mode+"/database_sql", func(b *testing.B) {
			for b.Loop() {
				var row modelsql.AccountSummary
				err := conn.QueryRowContext(ctx, text, 1, 7).Scan(&row.ID, &row.Name, &row.TagCount)
				if err != nil || row.TagCount != 1 {
					b.Fatal(row, err)
				}
			}
		})
		b.Run(mode+"/raw_as", func(b *testing.B) {
			for b.Loop() {
				rows, err := session.RawAs[modelsql.AccountSummary](ctx, text, 1, 7)
				if err != nil || len(rows) != 1 || rows[0].TagCount != 1 {
					b.Fatal(rows, err)
				}
			}
		})
		b.Run(mode+"/sqlc", func(b *testing.B) {
			for b.Loop() {
				row, err := report.AccountSummary(ctx, reports.AccountSummaryParams{ID: 1, TenantID: 7})
				if err != nil || row.TagCount != 1 {
					b.Fatal(row, err)
				}
			}
		})
		b.Run(mode+"/orm", func(b *testing.B) {
			for b.Loop() {
				row, err := q.Summary(ctx, modelsql.AccountSummaryParams{ID: 1, TenantID: 7})
				if err != nil || row.TagCount != 1 {
					b.Fatal(row, err)
				}
			}
		})
	}
}

// TestDashboardSQL verifies that a SQL-only report sees the caller's transaction and honors scope restrictions.
func TestDashboardSQL(t *testing.T) {
	pool, db := modelSQLFixture(t)
	ctx := t.Context()
	report := db.Query[analytics.Dashboard]()
	if typ := reflect.TypeOf(report); typ.NumMethod() != 1 || typ.Method(0).Name != "ByTag" {
		t.Fatal("expected only ByTag on the generated report")
	}
	check := func(d orm.DB, want int64) error {
		rows, err := d.Query[analytics.Dashboard]().ByTag(ctx, 7)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Label != "gold" || rows[0].Accounts != want {
			return fmt.Errorf("expected gold count %d, got %v", want, rows)
		}
		return nil
	}
	if err := check(db, 1); err != nil {
		t.Fatal(err)
	}
	discard := errors.New("discard")
	err := db.Transaction(ctx, func(tx orm.DB) error {
		if _, err := tx.Query[modelsql.Account]().WhereID(1).Delete(ctx); err != nil {
			return err
		}
		if err := check(tx, 0); err != nil {
			return err
		}
		return discard
	})
	if !errors.Is(err, discard) {
		t.Fatal(err)
	}
	if err := check(db, 1); err != nil {
		t.Fatal(err)
	}
	scoped := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy})
	for _, session := range []orm.DB{scoped, db.Shard("1")} {
		if _, err := session.Query[analytics.Dashboard]().ByTag(ctx, 7); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	}
}

// TestNamedMutations checks the affected count, rollback, and stored state independently.
func TestNamedMutations(t *testing.T) {
	ctx := t.Context()
	pool, db := modelSQLFixture(t)
	q := db.Query[modelsql.Account]()
	params := modelsql.AccountRenameParams{ID: 1, TenantID: 8, Name: "wrong"}
	if n, err := q.Rename(ctx, params); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := q.BumpVersion(ctx, modelsql.AccountBumpVersionParams{ID: 1, TenantID: 8}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	version, err := q.BumpVersion(ctx, modelsql.AccountBumpVersionParams{ID: 1, TenantID: 7})
	if err != nil || version.ID != 1 || version.Version != 2 {
		t.Fatal(version, err)
	}
	for _, session := range []orm.DB{db.Shard("x"), orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy})} {
		if _, err := session.Query[modelsql.Account]().Rename(ctx, params); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	}
	if _, err := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[modelsql.Account]().Rename(ctx, params); err == nil {
		t.Fatal("wrong dialect accepted")
	}
	params.TenantID = 7
	if _, err := q.Limit(2).Rename(ctx, params); err == nil {
		t.Fatal("lost limit")
	}
	statement := orm.SQLStatement{
		Dialect: orm.SQLite, Text: "UPDATE accounts SET name='bad' WHERE id=1 RETURNING name", Write: true, One: true,
	}.Bind(q.Query)
	_, err = statement.Projection(ctx, 1, func(v *int64, row *orm.SQLRow) { row.Field(v) })
	if err == nil {
		t.Fatal("expected conversion error")
	}
	var name string
	if err := pool.QueryRow("SELECT name FROM accounts WHERE id=1").Scan(&name); err != nil || name != "Acme" {
		t.Fatal(name, err)
	}
	if err := pool.QueryRow("SELECT name FROM accounts WHERE id=2").Scan(&name); err != nil || name != "Other" {
		t.Fatal(name, err)
	}
}
