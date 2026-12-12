package integration_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/goforj/orm/native/integration/catalog"
	"github.com/goforj/orm/native/integration/sqlc/reports"
)

// TestSharedTransaction verifies that the application owns commit and rollback for both clients.
func TestSharedTransaction(t *testing.T) {
	pool, db := catalogDB(t)
	ctx := t.Context()
	queries := reports.New(pool)
	for _, commit := range []bool{false, true} {
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		models := db.BindTx(tx)
		report := queries.WithTx(tx)
		a := catalog.Account{Name: "original", TenantID: 1}
		q := a.Query(models)
		if err := q.Insert(ctx, &a); err != nil {
			t.Fatal(err)
		}
		summary, err := report.AccountSummary(ctx, reports.AccountSummaryParams{ID: a.ID, TenantID: 1})
		if err != nil || summary.Name != "original" || summary.TagCount != 0 {
			t.Fatal(summary, err)
		}
		if _, err := report.AccountSummary(ctx, reports.AccountSummaryParams{ID: a.ID, TenantID: 2}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		n, err := report.RenameAccount(ctx, reports.RenameAccountParams{ID: a.ID, TenantID: 1, Name: "renamed"})
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if m, err := q.ByID(ctx, a.ID); err != nil || m.Name != "renamed" {
			t.Fatal(m, err)
		}
		if commit {
			err = tx.Commit()
		} else {
			err = tx.Rollback()
		}
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := a.Query(db).WhereID(a.ID).Exists(ctx); err != nil || ok != commit {
			t.Fatal(ok, err)
		}
	}
}
