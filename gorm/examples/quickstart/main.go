// Package main loads enabled monitors and their checks from SQLite.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm/examples/dashboard"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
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
	if err := db.Exec(dashboard.Schema).Error; err != nil {
		return err
	}
	monitor := uptime.Monitor{Name: "Checkout", Enabled: true}
	if err := monitor.Query(db).Insert(ctx, &monitor); err != nil {
		return err
	}
	if err := uptime.RecordCheck(ctx, db, monitor.ID, "up"); err != nil {
		return err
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
