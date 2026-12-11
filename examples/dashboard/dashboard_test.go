package dashboard_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/goforj/orm/examples/dashboard"
	"github.com/goforj/orm/examples/dashboard/accounts"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// TestDashboard verifies SQL counts and transaction visibility on both supported drivers.
func TestDashboard(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkDashboard(t, sqlite.Open(":memory:?_pragma=foreign_keys(1)")) })
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		t.Run("postgres", func(t *testing.T) { checkDashboard(t, postgres.Open(dsn)) })
	}
}

// checkDashboard keeps the temporary schema on one connection for the lifetime of the test.
func checkDashboard(t *testing.T, dialect gorm.Dialector) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	must(err)
	pool, err := db.DB()
	must(err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	schema, err := os.ReadFile("schema.sql")
	must(err)
	for stmt := range strings.SplitSeq(string(schema), ";") {
		if q := strings.TrimSpace(stmt); q != "" {
			must(db.Exec(strings.Replace(q, "CREATE TABLE", "CREATE TEMP TABLE", 1)).Error)
		}
	}
	must(db.Exec("INSERT INTO users VALUES (1,'Ada')").Error)
	must(db.Exec("INSERT INTO monitors (id,name,enabled,owner_id) VALUES (1,'API',TRUE,1),(2,'Web',FALSE,1),(3,'DNS',TRUE,NULL),(4,'Mail',FALSE,NULL)").Error)
	must(db.Exec("INSERT INTO checks VALUES (1,1,'up'),(2,1,'down'),(3,2,'up'),(4,2,'up')").Error)
	var selects int
	must(db.Callback().Row().After("gorm:row").Register("dashboard:reads", func(*gorm.DB) { selects++ }))
	ctx := t.Context()
	// The database accepts a dangling ID. Resolution fails only when the parent is requested.
	must(db.Exec("INSERT INTO checks VALUES (99,999,'down')").Error)
	orphan, err := uptime.Check{}.Query(db).ByID(ctx, 99)
	must(err)
	if orphan.MonitorID != 999 {
		t.Fatal(orphan)
	}
	if _, err := (uptime.Check{}).Query(db).WithMonitor().ByID(ctx, 99); err == nil || !strings.Contains(err.Error(), "parent missing") {
		t.Fatal("expected missing logical parent", err)
	}
	must(db.Exec("DELETE FROM checks WHERE id = 99").Error)
	checkNestedSelections(t, db, &selects)
	checkModelFilters(t, db)
	checkModelOrder(t, db)
	selects = 0
	rows, err := dashboard.Monitors(ctx, db, 3)
	must(err)
	if len(rows) != 3 || rows[0].Monitor.Name != "API" || len(rows[0].Monitor.Checks) != 2 || len(rows[1].Monitor.Checks) != 2 ||
		rows[0].Owner == nil || rows[0].Owner.Name != "Ada" || rows[1].Owner == nil || rows[1].Owner.ID != 1 ||
		rows[2].Owner != nil || len(rows[2].Monitor.Checks) != 0 || selects != 3 {
		t.Fatalf("page: %+v, %d SELECTs", rows, selects)
	}
	t.Logf("%d monitors with checks and owners: %d SELECTs", len(rows), selects)
	selects = 0
	rows, err = dashboard.Monitors(ctx, db, 0)
	must(err)
	if len(rows) != 0 || selects != 1 {
		t.Fatal("empty page", rows, selects)
	}
	rollback := errors.New("rollback dashboard")
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		users := accounts.User{}.Query(tx)
		monitors := uptime.Monitor{}.Query(tx)
		must(users.Update(ctx, 1, map[string]any{"name": "temporary owner"}))
		must(monitors.Update(ctx, 1, map[string]any{"name": "temporary monitor"}))
		rows, err := dashboard.Monitors(ctx, tx, 1)
		must(err)
		if len(rows) != 1 || rows[0].Owner == nil || rows[0].Owner.Name != "temporary owner" || rows[0].Monitor.Name != "temporary monitor" || len(rows[0].Monitor.Checks) != 2 {
			t.Fatal("transaction", rows)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	rows, err = dashboard.Monitors(ctx, db, 1)
	must(err)
	if len(rows) != 1 || rows[0].Owner == nil || rows[0].Owner.Name != "Ada" || rows[0].Monitor.Name != "API" {
		t.Fatal("rollback", rows)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := dashboard.Monitors(canceled, db, 3); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	checks := uptime.Check{}.Query(db)
	selects = 0
	history, err := checks.Where("status = ?", "down").WithMonitor().Limit(1).WithMonitor().All(ctx)
	must(err)
	if len(history) != 1 || history[0].Monitor == nil || history[0].Monitor.Name != "API" || selects != 2 {
		t.Fatal("inverse model query", history)
	}

	// Add 300 distinct owners to cross both loaders' 256-key batching boundary.
	for _, q := range []string{
		"INSERT INTO users WITH RECURSIVE n(id) AS (SELECT 5 UNION ALL SELECT id+1 FROM n WHERE id < 304) SELECT id,'Owner' FROM n",
		"INSERT INTO monitors (id,name,owner_id) SELECT id,'Service',id FROM users WHERE id >= 5",
	} {
		must(db.Exec(q).Error)
	}
	selects = 0
	rows, err = dashboard.Monitors(ctx, db, -1)
	must(err)
	if len(rows) != 304 || rows[303].Owner == nil || rows[303].Owner.ID != 304 || selects != 5 {
		t.Fatal("multiple batches", len(rows), selects, err)
	}
	t.Logf("%d monitors with checks and owners: %d SELECTs", len(rows), selects)

	// Recreate the source without a foreign key to exercise missing owners in the actual dashboard.
	must(db.Exec("DROP TABLE notes").Error)
	must(db.Exec("DROP TABLE checks").Error)
	if rows, err := dashboard.Monitors(ctx, db, 1); err == nil || rows != nil {
		t.Fatal("failed root include", rows, err)
	}
	must(db.Exec("DROP TABLE monitors").Error)
	must(db.Exec("CREATE TEMP TABLE monitors (id INTEGER PRIMARY KEY, name TEXT NOT NULL, owner_id INTEGER, enabled BOOLEAN DEFAULT TRUE)").Error)
	must(db.Exec("CREATE TEMP TABLE checks (id INTEGER PRIMARY KEY, monitor_id INTEGER, status TEXT)").Error)
	must(db.Exec("INSERT INTO monitors (id,name,owner_id) VALUES (1,'DNS',NULL),(2,'Web',999)").Error)
	selects = 0
	rows, err = dashboard.Monitors(ctx, db, 2)
	must(err)
	if len(rows) != 2 || rows[0].Owner != nil || rows[1].Owner != nil || selects != 3 {
		t.Fatal("logical keys", rows, selects)
	}
	selects = 0
	rows, err = dashboard.Monitors(ctx, db, 1)
	must(err)
	if len(rows) != 1 || rows[0].Owner != nil || selects != 2 {
		t.Fatal("all-null keys", rows, selects)
	}
	must(db.Exec("DROP TABLE users").Error)
	if rows, err := dashboard.Monitors(ctx, db, 2); err == nil || rows != nil {
		t.Fatal("failed target", rows, err)
	}
}

// checkModelFilters verifies filter isolation and keeps scoped key operations from ignoring a selection.
func checkModelFilters(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	root := uptime.Monitor{}.Query(db)
	active := root.Where("enabled = ?", true)
	if _, err := active.Where("name = ?", "owner's monitor").ByID(ctx, 1); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("bound filter", err)
	}
	rows, err := active.All(ctx)
	if err != nil || len(rows) != 2 {
		t.Fatal("reused filter", rows, err)
	}
	if rows, err := root.Where("missing_column = ?", 1).All(ctx); err == nil || rows != nil {
		t.Fatal("unknown filter column", rows, err)
	}
	if _, err := root.Limit(1).ByIDs(ctx, []int64{1}); err == nil {
		t.Fatal("scoped bulk lookup ignored limit")
	}
	if err := root.WithChecks().Insert(ctx, &uptime.Monitor{}); err == nil {
		t.Fatal("scoped insert ignored preload")
	}
	if err := active.Delete(ctx, 2); err == nil {
		t.Fatal("scoped delete ignored filter")
	}
	if err := active.Update(ctx, 2, map[string]any{"enabled": true}); err == nil {
		t.Fatal("scoped update ignored filter")
	}
	for _, fields := range []map[string]any{nil, {"id": 3}, {"checks": 2}} {
		if err := root.Update(ctx, 2, fields); err == nil {
			t.Fatal("accepted invalid update", fields)
		}
	}
}

// checkModelOrder checks root sort precedence, stable ties, and independent association ordering.
func checkModelOrder(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	root := uptime.Monitor{}.Query(db)
	enabledFirst := root.OrderByDesc("enabled")
	rows, err := enabledFirst.OrderByDesc("name").WithChecks().Limit(2).All(ctx)
	if err != nil || len(rows) != 2 || rows[0].Name != "DNS" || rows[1].Name != "API" || len(rows[1].Checks) != 2 || rows[1].Checks[0].ID != 1 || rows[1].Checks[1].ID != 2 {
		t.Fatal("ordered page with checks", rows, err)
	}
	ascending, err := root.OrderBy("name").All(ctx)
	if err != nil || len(ascending) != 4 || ascending[0].Name != "API" || ascending[1].Name != "DNS" {
		t.Fatal("ascending names", ascending, err)
	}
	tied, err := enabledFirst.Limit(1).All(ctx)
	if err != nil || len(tied) != 1 || tied[0].ID != 1 {
		t.Fatal("primary key tie breaker", tied, err)
	}
	reversed, err := root.OrderByDesc("id").Limit(1).All(ctx)
	if err != nil || len(reversed) != 1 || reversed[0].ID != 4 {
		t.Fatal("descending primary key", reversed, err)
	}
	if rows, err := root.OrderBy("name DESC").All(ctx); err == nil || rows != nil {
		t.Fatal("invalid mapped column", rows, err)
	}
	if err := root.OrderBy("name").Delete(ctx, 1); err == nil {
		t.Fatal("ordered key operation")
	}
}
