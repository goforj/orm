// Package main runs a monitoring workflow using a temporary SQLite database.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm/internal/fixture"
	"github.com/goforj/orm/gorm/internal/testapp/models"
	"github.com/goforj/orm/gorm/internal/testapp/monitoring"
	"gorm.io/gorm"
)

// run shows the data returned from one committed failure.
func run() error {
	db, err := gorm.Open(sqlite.Open(":memory:?_pragma=foreign_keys(1)"))
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := fixture.Migrate(db); err != nil {
		return err
	}
	ctx := context.Background()
	s := models.NewStore(db)
	monitor := models.Monitor{Name: "checkout", Enabled: true}
	if err := s.Monitors.Insert(ctx, &monitor); err != nil {
		return err
	}
	check, err := monitoring.NewRepository(s).RecordFailure(ctx, monitor.ID, nil)
	if err != nil {
		return err
	}
	saved, err := s.Monitors.With(s.Monitors.Checks).ByID(ctx, monitor.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s: enabled=%t, checks=%d, check #%d=%s\n", saved.Name, saved.Enabled, len(saved.Checks), check.ID, check.Status)
	// checkout: enabled=false, checks=1, check #1=down
	return nil
}

// main reports failures to the calling shell.
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
