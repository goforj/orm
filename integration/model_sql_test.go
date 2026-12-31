package integration_test

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/examples/analytics"
	"goforj.dev/orm/integration/examples/models"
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
	accounts := db.Query[models.Account]()
	row, err := accounts.ByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	tagged, err := accounts.Tagged(7, "gold").All(ctx)
	if err != nil || len(tagged) != 1 || tagged[0] != row {
		t.Fatal(tagged, err)
	}
	summary, err := accounts.Summary(models.AccountSummaryParams{ID: row.ID, TenantID: row.TenantID}).First(ctx)
	if err != nil || summary.Name != "Acme" || summary.TagCount != 1 {
		t.Fatal(summary, err)
	}
	t.Logf("%s has %d matching tag", summary.Name, summary.TagCount)
	if _, err := accounts.Summary(models.AccountSummaryParams{ID: 1, TenantID: 8}).First(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	discard := errors.New("discard")
	a := models.Account{TenantID: 7, Name: "New"}
	err = db.Transaction(ctx, func(tx orm.DB) error {
		q := tx.Query[models.Account]()
		if err := q.Insert(ctx, &a); err != nil {
			return err
		}
		got, err := q.Summary(models.AccountSummaryParams{ID: a.ID, TenantID: a.TenantID}).First(ctx)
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

// TestModelSQLRead proves the terminal chooses the context and scan length on every call.
func TestModelSQLRead(t *testing.T) {
	pool, _ := modelSQLFixture(t)
	var reads []orm.Event
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Hooks: orm.Hooks{
		After: func(_ context.Context, _ orm.DB, event orm.Event) error {
			reads = append(reads, event)
			return nil
		},
	}})
	accounts := db.Query[models.Account]()
	tagged := accounts.Tagged(7, "gold")
	if len(reads) != 0 {
		t.Fatal("building a query ran SQL")
	}
	if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name) VALUES (3,7,'Elm'); INSERT INTO memberships VALUES (3,'first')"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	first, err := tagged.First(ctx)
	if err != nil || first.Name != "Acme" {
		t.Fatal(first, err)
	}
	all, err := tagged.All(ctx)
	if err != nil || len(all) != 2 || all[0] != first || all[1].Name != "Elm" {
		t.Fatal(all, err)
	}
	if len(reads) != 2 || reads[0].Rows != 1 || reads[1].Rows != 2 || reads[0].Table != "accounts" || reads[1].Write {
		t.Fatalf("unexpected statement events %+v", reads)
	}
	a := models.Accounts()
	built, err := accounts.Filter(a.TenantID.Eq(7)).Sort(a.ID.Asc()).All(ctx)
	if err != nil || !slices.Equal(built, all) {
		t.Fatal("expected the same models", built, all, err)
	}
	missing := accounts.Tagged(7, "silver")
	if _, err := missing.First(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if rows, err := missing.All(ctx); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := tagged.All(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if rows, err := tagged.All(ctx); err != nil || !slices.Equal(rows, all) {
		t.Fatal("reusing a query retained its previous context", rows, err)
	}
}

// TestModelSQLFirstLimit verifies the distinction between limiting a statement
// and stopping a scan after the first match.
func TestModelSQLFirstLimit(t *testing.T) {
	pool, _ := modelSQLFixture(t)
	var log bytes.Buffer
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: orm.NewConsoleLogger(&log)})
	accounts := db.Query[models.Account]()
	if _, err := accounts.Sort(models.Accounts().ID.Asc()).First(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "LIMIT 1") {
		t.Fatalf("builder did not limit the statement: %s", log.String())
	}
	log.Reset()
	if _, err := accounts.Tagged(7, "gold").First(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "ORDER BY a.id") || strings.Contains(log.String(), "LIMIT") {
		t.Fatalf("unexpected handwritten statement: %s", log.String())
	}
}

// TestModelSQLBuildAllocations keeps query construction independent of the driver.
func TestModelSQLBuildAllocations(t *testing.T) {
	_, db := modelSQLFixture(t)
	accounts := db.Query[models.Account]()
	var tagged models.AccountTaggedQuery
	var summary models.AccountSummaryQuery
	allocs := testing.AllocsPerRun(100, func() {
		tagged = accounts.Tagged(7, "gold")
		summary = accounts.Summary(models.AccountSummaryParams{ID: 1, TenantID: 7})
	})
	if allocs != 0 {
		t.Fatalf("building two SQL reads used %.1f allocations", allocs)
	}
	row, err := tagged.First(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := summary.First(t.Context())
	if err != nil || row.ID != got.ID {
		t.Fatal(row, got, err)
	}
}

// TestModelSQLMethods keeps each SQL result limited to its declared cardinality.
func TestModelSQLMethods(t *testing.T) {
	_, db := modelSQLFixture(t)
	accounts := db.Query[models.Account]()
	for _, tc := range []struct {
		query any
		want  []string
	}{
		{accounts.Tagged(7, "gold"), []string{"All", "First"}},
		{accounts.Summary(models.AccountSummaryParams{}), []string{"First"}},
	} {
		typ := reflect.TypeOf(tc.query)
		var got []string
		for i := 0; i < typ.NumMethod(); i++ {
			got = append(got, typ.Method(i).Name)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v has methods %v, want %v", typ, got, tc.want)
		}
	}
}

// TestModelSQLScope prevents a handwritten statement from silently dropping a constraint.
func TestModelSQLScope(t *testing.T) {
	pool, db := modelSQLFixture(t)
	ctx := t.Context()
	q := db.Query[models.Account]()
	for _, tc := range []struct {
		query  models.AccountQuery
		clause string
	}{
		{q.Filter(models.Accounts().ID.Eq(2)), "filters"},
		{q.Limit(1), "pagination"},
		{q.OnlyDeleted(), "visibility rules"},
		{q.Sort(models.Accounts().ID.Desc()), "sorting"},
	} {
		if _, err := tc.query.Tagged(7, "gold").All(ctx); err == nil || !strings.Contains(err.Error(), tc.clause) {
			t.Fatalf("expected named SQL to identify %s, got %v", tc.clause, err)
		}
	}
	scoped := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy})
	for _, d := range []orm.DB{scoped, db.Shard("1")} {
		if _, err := d.Query[models.Account]().Tagged(7, "gold").First(ctx); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	}
	wrongDialect := orm.Open(pool, orm.Config{Dialect: orm.Postgres})
	if _, err := wrongDialect.Query[models.Account]().Tagged(7, "gold").All(ctx); err == nil || !strings.Contains(err.Error(), "generated for sqlite") {
		t.Fatal(err)
	}
	if _, err := scoped.Query[models.Account]().Summary(models.AccountSummaryParams{ID: 1, TenantID: 7}).First(ctx); !errors.Is(err, orm.ErrScope) {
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
		q := session.Query[models.Account]()
		text, _, _ := strings.Cut(summarySource, ";")
		b.Run(mode+"/database_sql", func(b *testing.B) {
			for b.Loop() {
				var row models.AccountSummary
				err := conn.QueryRowContext(ctx, text, 1, 7).Scan(&row.ID, &row.Name, &row.TagCount)
				if err != nil || row.TagCount != 1 {
					b.Fatal(row, err)
				}
			}
		})
		b.Run(mode+"/raw_as", func(b *testing.B) {
			for b.Loop() {
				rows, err := session.RawAs[models.AccountSummary](ctx, text, 1, 7)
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
				row, err := q.Summary(models.AccountSummaryParams{ID: 1, TenantID: 7}).First(ctx)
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
		if _, err := tx.Query[models.Account]().WhereID(1).Delete(ctx); err != nil {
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
	q := db.Query[models.Account]()
	params := models.AccountRenameParams{ID: 1, TenantID: 8, Name: "wrong"}
	if n, err := q.Rename(ctx, params); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := q.BumpVersion(ctx, models.AccountBumpVersionParams{ID: 1, TenantID: 8}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	version, err := q.BumpVersion(ctx, models.AccountBumpVersionParams{ID: 1, TenantID: 7})
	if err != nil || version.ID != 1 || version.Version != 2 {
		t.Fatal(version, err)
	}
	for _, session := range []orm.DB{db.Shard("x"), orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy})} {
		if _, err := session.Query[models.Account]().Rename(ctx, params); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
	}
	if _, err := orm.Open(pool, orm.Config{Dialect: orm.Postgres}).Query[models.Account]().Rename(ctx, params); err == nil {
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
