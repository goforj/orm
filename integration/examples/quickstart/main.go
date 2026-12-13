// Command quickstart records a service check and loads it with its monitor.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	_ "github.com/glebarez/go-sqlite"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// main owns the pool for the lifetime of this example.
func main() {
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		log.Fatal(err)
	}
	// Each SQLite connection would otherwise see a separate in-memory database.
	pool.SetMaxOpenConns(1)
	err = run(context.Background(), pool)
	pool.Close()
	if err != nil {
		log.Fatal(err)
	}
}

// run starts with an empty database so each invocation produces the same output.
func run(ctx context.Context, pool *sql.DB) error {
	if _, err := pool.ExecContext(ctx, `
        CREATE TABLE monitors (
            id INTEGER PRIMARY KEY, name TEXT NOT NULL, enabled BOOLEAN DEFAULT TRUE,
            last_status TEXT DEFAULT '', owner_id INTEGER
        );
        CREATE TABLE checks (
            id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL, status TEXT NOT NULL
        );`); err != nil {
		return err
	}

	// readme:begin open
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	// readme:end open

	// readme:begin insert
	monitor := dashboard.Monitor{Name: "Checkout", Enabled: true}
	if err := monitor.Query(db).Insert(ctx, &monitor); err != nil {
		return err
	}
	// readme:end insert

	if err := dashboard.RecordCheck(ctx, db, monitor.ID, "up"); err != nil {
		return err
	}

	// readme:begin read
	monitors, err := dashboard.Monitor{}.Query(db).
		Where("enabled = ?", true).
		OrderByDesc("id").
		Limit(50).
		WithChecks().
		All(ctx)
	if err != nil {
		return err
	}

	for _, monitor := range monitors {
		for _, check := range monitor.Checks {
			fmt.Println(monitor.Name, check.Status)
			// Checkout up
		}
	}
	// readme:end read
	return nil
}
