// Package uptime exercises the store generated for an app without physical foreign keys.
package uptime

import (
	"os"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// TestLogicalRelationships reads model-declared links from ordinary nullable integer columns.
func TestLogicalRelationships(t *testing.T) {
	var dialect gorm.Dialector = sqlite.Open(":memory:")
	if os.Getenv("ORM_TEST_DRIVER") == "postgres" {
		dialect = postgres.Open(os.Getenv("ORM_POSTGRES_DSN"))
	}
	db, err := gorm.Open(dialect)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	for _, stmt := range []string{
		"CREATE TEMP TABLE monitors (id INTEGER PRIMARY KEY, name TEXT NOT NULL)",
		"CREATE TEMP TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL, probe_ref INTEGER)",
		"CREATE TEMP TABLE settings (id INTEGER PRIMARY KEY, monitor_id INTEGER)",
		"CREATE TEMP TABLE audits (id INTEGER PRIMARY KEY, monitor_id INTEGER NOT NULL, check_id INTEGER NOT NULL)",
		"INSERT INTO audits VALUES (7,1,1)",
		"INSERT INTO monitors VALUES (1,'edge'), (2,'empty')",
		"INSERT INTO checks VALUES (1,2,1), (2,1,NULL), (3,1,99)",
		"INSERT INTO settings VALUES (1,1)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := NewStore(db)
	m, c := s.Monitors, s.Checks
	reads := 0
	if err := db.Callback().Row().After("gorm:row").Register("logical:reads", func(*gorm.DB) { reads++ }); err != nil {
		t.Fatal(err)
	}
	rows, err := m.With(m.Checks.With(c.Monitor, c.Audits.With(s.Audits.Check))).With(m.Setting).All(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || len(rows[0].Checks) != 1 || rows[0].Checks[0].ID != 1 || rows[0].Checks[0].Monitor == nil || rows[0].Checks[0].Monitor.Name != "edge" || rows[0].Setting == nil || rows[0].Setting.ID != 1 || rows[1].Checks == nil || len(rows[1].Checks) != 0 || rows[1].Setting != nil || reads != 6 {
		t.Fatalf("loaded rows: %+v (%d SELECTs)", rows, reads)
	}
	history := rows[0].Checks[0].Audits
	if len(history) != 1 || history[0].ID != 7 || history[0].Check == nil || history[0].Check.ID != 1 {
		t.Fatal("second HasMany pair", history)
	}
	unlinked, err := c.With(c.Monitor).ByID(t.Context(), 2)
	if err != nil || unlinked.Monitor != nil {
		t.Fatal("NULL link", unlinked, err)
	}
	if partial, err := c.With(c.Monitor).All(t.Context()); err == nil || !strings.Contains(err.Error(), "parent missing") || partial != nil {
		t.Fatal("dangling link", partial, err)
	}
}
