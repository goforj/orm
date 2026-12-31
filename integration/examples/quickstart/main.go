// Command quickstart records a service check and loads it with its monitor.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/sqlite"
)

// main owns the pool for the lifetime of this example.
func main() {
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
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
        );
        CREATE TABLE notes (
            id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL, owner_kind TEXT NOT NULL, body TEXT NOT NULL
        );`); err != nil {
		return err
	}

	// readme:begin open
	db := orm.Open(pool, orm.Config{
		Dialect: orm.SQLite,
	})
	// readme:end open

	// readme:begin insert
	monitor := dashboard.Monitor{
		Name:    "Checkout",
		Enabled: true,
	}
	err := db.Query[dashboard.Monitor]().
		Insert(ctx, &monitor)
	// readme:end insert
	if err != nil {
		return err
	}

	if err := dashboard.RecordCheck(ctx, db, monitor.ID, "up"); err != nil {
		return err
	}

	// readme:begin read
	m := dashboard.Monitors()

	active := db.Query[dashboard.Monitor]().
		Filter(m.Enabled.Eq(true)).
		Sort(m.ID.Desc()).
		Limit(50)

	monitors, err := active.WithChecks().All(ctx)
	// readme:end read
	if err != nil {
		return err
	}

	for _, monitor := range monitors {
		for _, check := range monitor.Checks {
			fmt.Println(monitor.Name, "is", check.Status)
			// Checkout is up
		}
	}

	// readme:begin overview_counts
	type Summary struct {
		Name   string
		Checks int64
	}

	checks := dashboard.Monitor{}.WithChecks()
	summaries, err := active.Report[Summary]().
		WithCount(checks).
		All(ctx)
	// readme:end overview_counts
	if err != nil {
		return err
	}
	if len(summaries) != 1 || summaries[0] != (Summary{Name: "Checkout", Checks: 1}) {
		return fmt.Errorf("unexpected check counts %v", summaries)
	}

	// Give both owners the same numeric ID so the example exercises the discriminator.
	if len(monitors) != 1 || len(monitors[0].Checks) != 1 {
		return fmt.Errorf("expected one monitor with one check")
	}
	checkID := monitors[0].Checks[0].ID
	for _, note := range []dashboard.Note{
		{OwnerID: monitor.ID, OwnerKind: "monitor", Body: "Production"},
		{OwnerID: checkID, OwnerKind: "check", Body: "HTTP 200"},
	} {
		if err := db.Query[dashboard.Note]().Insert(ctx, &note); err != nil {
			return err
		}
	}

	// readme:begin nested
	page, err := active.
		WithChecks(dashboard.Check{}.WithNotes()).
		WithNotes().
		All(ctx)
	if err != nil {
		return err
	}

	for _, monitor := range page {
		for _, note := range monitor.Notes {
			fmt.Println("Monitor note:", note.Body)
			// Monitor note: Production
		}
		for _, check := range monitor.Checks {
			for _, note := range check.Notes {
				fmt.Println("Check note:", note.Body)
				// Check note: HTTP 200
			}
		}
	}
	// readme:end nested

	// readme:begin disable
	id := monitor.ID
	err = db.Query[dashboard.Monitor]().
		UpdateOne(ctx, id, m.Enabled.Set(false))
	// readme:end disable
	if err != nil {
		return err
	}
	saved, err := db.Query[dashboard.Monitor]().ByID(ctx, id)
	if err != nil {
		return err
	}
	if saved.Enabled || saved.Name != monitor.Name || saved.LastStatus != "up" {
		return fmt.Errorf("unexpected monitor after disabling checks: %+v", saved)
	}
	return nil
}
