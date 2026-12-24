// Command firstquery creates a monitor once and reads its check history.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	"example.com/app/internal/monitoring/dashboard"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// main reports errors after the application has closed its pool.
func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// run uses the same SQLite file that ormgen inspected.
func run(ctx context.Context) error {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	monitors := db.Query[dashboard.Monitor]()
	checkout, err := monitors.OnConflict(dashboard.Monitors().Name).
		FindOrCreate(ctx, dashboard.Monitor{Name: "Checkout", Enabled: true})
	if err != nil {
		return err
	}

	row, err := monitors.WithChecks().ByID(ctx, checkout.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s has %d checks\n", row.Name, len(row.Checks))
	// Checkout has 0 checks
	return nil
}
