package integration_test

import (
	"context"
	"database/sql"
	"fmt"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/examples/analytics"
	"goforj.dev/orm/integration/examples/models"
	"goforj.dev/sqlite"
)

// Example_namedSQL runs both kinds of generated methods against one SQLite database.
func Example_namedSQL() {
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		panic(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec(schema); err != nil {
		panic(err)
	}
	if _, err := pool.Exec(`
		INSERT INTO accounts(id, tenant_id, name) VALUES (1, 7, 'Acme'), (2, 7, 'Elm'), (3, 7, 'Oak');
		INSERT INTO tags(id, tenant_id, label) VALUES ('g', 7, 'gold'), ('s', 7, 'silver');
		INSERT INTO memberships VALUES (1, 'g'), (2, 'g'), (1, 's');`); err != nil {
		panic(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	if err := showNamedSQL(context.Background(), db); err != nil {
		panic(err)
	}
	// Output:
	// 3 accounts
	// Acme
	// Elm
	// Acme has 2 tags
	// gold 2
	// silver 1
	// 1 account renamed
	// New account has 0 tags
}

// showNamedSQL uses the same session for fluent lookups and handwritten queries.
func showNamedSQL(ctx context.Context, db orm.DB) error {
	// readme:begin tagged_accounts
	accounts := db.Query[models.Account]()
	a := models.Accounts()

	all, err := accounts.
		Filter(a.TenantID.Eq(7)).
		All(ctx)
	if err != nil {
		return err
	}
	fmt.Println(len(all), "accounts")
	// 3 accounts

	gold, err := accounts.
		Tagged(7, "gold").
		All(ctx)
	if err != nil {
		return err
	}
	for _, account := range gold {
		fmt.Println(account.Name)
	}
	// Acme
	// Elm
	// readme:end tagged_accounts

	// readme:begin tag_summary
	account, err := accounts.Tagged(7, "gold").First(ctx)
	if err != nil {
		return err
	}
	summary, err := accounts.Summary(models.AccountSummaryParams{
		ID:       account.ID,
		TenantID: account.TenantID,
	}).First(ctx)
	if err != nil {
		return err
	}
	fmt.Println(summary.Name, "has", summary.TagCount, "tags")
	// Acme has 2 tags
	// readme:end tag_summary

	// readme:begin tag_report
	rows, err := db.Query[analytics.Dashboard]().ByTag(ctx, 7)
	if err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Println(row.Label, row.Accounts)
	}
	// gold 2
	// silver 1
	// readme:end tag_report

	// readme:begin rename_account
	changed, err := accounts.Rename(ctx, models.AccountRenameParams{
		ID:       account.ID,
		TenantID: account.TenantID,
		Name:     "Acme Studio",
	})
	if err != nil {
		return err
	}
	fmt.Println(changed, "account renamed")
	// 1 account renamed
	// readme:end rename_account

	// readme:begin tag_transaction
	return db.Transaction(ctx, func(tx orm.DB) error {
		accounts := tx.Query[models.Account]()
		account := models.Account{TenantID: 7, Name: "New account"}
		if err := accounts.Insert(ctx, &account); err != nil {
			return err
		}
		summary, err := accounts.Summary(models.AccountSummaryParams{
			ID:       account.ID,
			TenantID: account.TenantID,
		}).First(ctx)
		if err != nil {
			return err
		}
		fmt.Println(summary.Name, "has", summary.TagCount, "tags")
		// New account has 0 tags
		return nil
	})
	// readme:end tag_transaction
}
