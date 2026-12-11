// Package main loads enabled monitors and their checks from SQLite.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/examples/dashboard"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// run sets up one endpoint and reads its latest observation.
func run(ctx context.Context) error {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	for _, stmt := range []string{dashboard.Schema,
		"INSERT INTO monitors (id, name, enabled) VALUES (1, 'Checkout', TRUE)",
		"INSERT INTO checks (id, monitor_id, status) VALUES (1, 1, 'up')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	// readme:begin query
	monitors, err := uptime.Monitor{}.Query(db).
		Where("enabled = ?", true).
		OrderBy("name").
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
	// readme:end query
	return nil
}

// main reports query failures to the shell.
func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
