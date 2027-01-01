package main

import (
	"database/sql"
	_ "embed"
	"testing"

	"example.com/app/dashboard"
	"goforj.dev/orm"
	"goforj.dev/orm/ormtest"
	"goforj.dev/sqlite"
)

//go:embed schema.sql
var schema string

// TestEnabled checks that disabling a monitor hides it from the active list.
func TestEnabled(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec(schema); err != nil {
		t.Fatal(err)
	}

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	m := dashboard.Monitors()
	monitors := db.Query[dashboard.Monitor]()
	active := monitors.Filter(m.Enabled.Eq(true))
	ormtest.RequireCount(t, active, 2)

	if err := monitors.UpdateOne(t.Context(), 1, m.Enabled.Set(false)); err != nil {
		t.Fatal(err)
	}
	ormtest.RequireMissing(t, active.WhereID(1))
	ormtest.RequireExists(t, monitors.WhereID(1))
}
