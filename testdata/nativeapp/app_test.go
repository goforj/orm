package app_test

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"example.com/app/internal/audit"
	"example.com/app/internal/catalog"
	"example.com/app/internal/monitoring/dashboard"
	"example.com/app/internal/reports"

	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// appDB limits the pool so a query escaping the caller's transaction cannot silently succeed.
func appDB(t *testing.T) (context.Context, *sql.DB, orm.DB) {
	t.Helper()
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx, pool, orm.Open(pool, orm.Config{Dialect: orm.SQLite})
}

// TestDomains checks a cross-package foreign key without an import cycle.
func TestDomains(t *testing.T) {
	ctx, _, db := appDB(t)
	a := catalog.Account{Name: "demo", TenantID: 1}
	if err := a.Query(db).Insert(ctx, &a); err != nil {
		t.Fatal(err)
	}
	accounts := a.Query(db)
	if err := accounts.UpdateOne(ctx, a.ID, catalog.AccountNameUpdate{}); err != nil {
		t.Fatal(err)
	}
	if n, err := accounts.UpdateEach(ctx, accounts.Edit(a.ID, catalog.AccountNameUpdate{Name: "renamed"})); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	e := audit.Event{AccountID: a.ID, Title: "created"}
	if err := e.Query(db).Insert(ctx, &e); err != nil {
		t.Fatal(err)
	}
	pairs, err := orm.Join(ctx, a.Query(db), "id", e.Query(db), "account_id")
	if err != nil || len(pairs) != 1 || !pairs[0].Right.Custom() || pairs[0].Left.ID != a.ID || pairs[0].Left.Name != "renamed" {
		t.Fatal(pairs, err)
	}
}

// TestReport checks that sqlc sees relationships before the caller decides to commit.
func TestReport(t *testing.T) {
	ctx, pool, db := appDB(t)
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	models := db.BindTx(tx)
	a := catalog.Account{Name: "report", TenantID: 2}
	tag := catalog.Tag{ID: "red", TenantID: a.TenantID, Label: "Red"}
	if err := a.Query(models).Insert(ctx, &a); err != nil {
		t.Fatal(err)
	}
	if err := tag.Query(models).Insert(ctx, &tag); err != nil {
		t.Fatal(err)
	}
	if err := a.EditTags(models).Attach(ctx, tag.ID); err != nil {
		t.Fatal(err)
	}
	report, err := reports.New(pool).WithTx(tx).AccountSummary(ctx, reports.AccountSummaryParams{ID: a.ID, TenantID: a.TenantID})
	if err != nil || report.TagCount != 1 {
		t.Fatal(report, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if exists, err := a.Query(db).WhereID(a.ID).Exists(ctx); err != nil || exists {
		t.Fatal(exists, err)
	}
}

// TestMonitorHistory exercises generated nested loads across a page boundary.
func TestMonitorHistory(t *testing.T) {
	ctx, _, db := appDB(t)
	q := dashboard.Monitor{}.Query(db)
	for _, name := range []string{"api", "web"} {
		m := dashboard.Monitor{Name: name, Enabled: true}
		if err := q.Insert(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if err := dashboard.RecordCheck(ctx, db, m.ID, "down"); err != nil {
			t.Fatal(err)
		}
		check, err := dashboard.Check{}.Query(db).Where("monitor_id = ?", m.ID).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		note := dashboard.Note{OwnerID: check.ID, OwnerKind: "check", Body: name}
		if err := note.Query(db).Insert(ctx, &note); err != nil {
			t.Fatal(err)
		}
	}
	c := dashboard.Check{}.Columns()
	down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
	type summary struct {
		ChecksCount int64
		ChecksMax   *int64
	}
	counts, err := q.Report[summary]().WithCount(down).WithMax(down, c.ID).All(ctx)
	if err != nil || len(counts) != 2 || counts[0].ChecksCount != 1 || counts[1].ChecksCount != 1 || counts[0].ChecksMax == nil || counts[1].ChecksMax == nil {
		t.Fatal(counts, err)
	}
	history := q.Sort(dashboard.Monitor{}.Columns().ID.Asc()).Limit(1).WithChecks(dashboard.Check{}.WithNotes())
	var last *dashboard.Monitor
	for i, name := range []string{"api", "web"} {
		page, more, err := history.PageAfter(ctx, last)
		if err != nil || len(page) != 1 || more != (i == 0) {
			t.Fatal(page, more, err)
		}
		last = &page[0]
		if last.Name != name || last.LastStatus != "down" || len(last.Checks) != 1 || len(last.Checks[0].Notes) != 1 || last.Checks[0].Notes[0].Body != name {
			t.Fatal(last)
		}
	}
}
