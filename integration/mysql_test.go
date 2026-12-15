package integration_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// mysqlWriter keeps session settings on one connection and isolates trigger DDL.
func mysqlWriter(t *testing.T, interpolate, multi bool) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("ORM_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable MySQL")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.InterpolateParams, cfg.MultiStatements = interpolate, multi
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(orm.MySQLBatchConnector(connector))
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	table := "batch_" + strings.ToLower(rand.Text())
	if _, err := pool.Exec("CREATE TABLE " + table + " (id BIGINT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(120) UNIQUE, enabled BOOLEAN, last_status VARCHAR(40), owner_id BIGINT) ENGINE=InnoDB"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec("DROP TABLE " + table); err != nil {
			t.Error(err)
		}
	})
	return pool, table
}

// mysqlConfig routes generated queries to this test's isolated table.
func mysqlConfig(table string) orm.Config {
	return orm.Config{Dialect: orm.MySQL, Table: func(string, string) (string, error) { return table, nil }}
}

// TestMySQLBatchKeys matches each input to persisted data across command boundaries.
func TestMySQLBatchKeys(t *testing.T) {
	pool, table := mysqlWriter(t, true, true)
	ctx := t.Context()
	for _, stmt := range []string{"SET SESSION auto_increment_increment=7", "CREATE TRIGGER " + table + "_id BEFORE INSERT ON " + table + " FOR EACH ROW SET NEW.id=IF(NEW.name='forced',90001,NEW.id)"} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db := orm.Open(pool, mysqlConfig(table))
	rows := make([]dashboard.Monitor, 257)
	for i := range rows {
		rows[i].Name = fmt.Sprintf("%d '?; -- \\ \x00 🐬", i)
	}
	rows[100].Name = "forced"
	if err := (dashboard.Monitor{}).Query(db).InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if rows[1].ID-rows[0].ID != 7 || rows[100].ID != 90001 {
		t.Fatalf("unexpected keys %d %d %d", rows[0].ID, rows[1].ID, rows[100].ID)
	}
	got, err := pool.Query("SELECT id,name FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	defer got.Close()
	values := map[int64]string{}
	for got.Next() {
		var id int64
		var name string
		if err := got.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		values[id] = name
	}
	if err := got.Err(); err != nil || len(values) != len(rows) {
		t.Fatalf("read %d rows: %v", len(values), err)
	}
	for i, row := range rows {
		if values[row.ID] != row.Name {
			t.Fatalf("row %d got wrong key %d", i, row.ID)
		}
	}
}

// TestMySQLBatchRollback keeps outer work and discards keys after late SQL and scope failures.
func TestMySQLBatchRollback(t *testing.T) {
	pool, table := mysqlWriter(t, true, true)
	ctx := t.Context()
	cfg := mysqlConfig(table)
	cfg.Policy = func(context.Context, orm.Route) ([]orm.Constraint, error) {
		return []orm.Constraint{{Column: "last_status", Value: "up"}}, nil
	}
	err := orm.Open(pool, cfg).Transaction(ctx, func(db orm.DB) error {
		q := dashboard.Monitor{}.Query(db)
		if err := q.Insert(ctx, &dashboard.Monitor{Name: "keep", LastStatus: "up"}); err != nil {
			return err
		}
		rows := make([]dashboard.Monitor, 131)
		for i := range rows {
			rows[i] = dashboard.Monitor{Name: fmt.Sprint(i), LastStatus: "up"}
		}
		rows[129].Name = "keep"
		var duplicate *mysql.MySQLError
		if err := q.InsertMany(ctx, rows); !errors.As(err, &duplicate) || duplicate.Number != 1062 {
			return fmt.Errorf("expected duplicate: %v", err)
		}
		rows[129] = dashboard.Monitor{Name: "denied", LastStatus: "down"}
		if err := q.InsertMany(ctx, rows); !errors.Is(err, orm.ErrScope) {
			return fmt.Errorf("expected scope error: %v", err)
		}
		for i, row := range rows {
			if row.ID != 0 {
				return fmt.Errorf("key published at %d", i)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 1 {
		t.Fatalf("retained %d: %v", n, err)
	}
}

// TestMySQLBatchSettings rejects incomplete opt-ins without retrying a partial write.
func TestMySQLBatchSettings(t *testing.T) {
	for _, multi := range []bool{false, true} {
		pool, table := mysqlWriter(t, !multi, multi)
		db := orm.Open(pool, mysqlConfig(table))
		rows := []dashboard.Monitor{{Name: "first"}, {Name: "second"}}
		if err := (dashboard.Monitor{}).Query(db).InsertMany(t.Context(), rows); err == nil {
			t.Fatal("accepted incomplete configuration")
		}
		var n int
		if err := pool.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("retained %d: %v", n, err)
		}
	}
}

// TestMySQLBatchBoundary checks that one statement needs no savepoint while hooks and multiple chunks remain atomic.
func TestMySQLBatchBoundary(t *testing.T) {
	pool, table := mysqlWriter(t, false, false)
	ctx := t.Context()
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	cfg := mysqlConfig(table)
	q := dashboard.Monitor{}.Query(orm.Open(pool, cfg).BindTx(tx))
	saves := func() int {
		var name string
		var n int
		if err := tx.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_savepoint'").Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	start := saves()
	first := dashboard.Monitor{Name: "first"}
	if err := q.InsertManyWithoutIDs(ctx, []dashboard.Monitor{first}); err != nil {
		t.Fatal(err)
	}
	if err := q.InsertManyWithoutIDs(ctx, []dashboard.Monitor{{Name: "second"}, first}); err == nil {
		t.Fatal("duplicate")
	}
	if n := saves(); n != start {
		t.Fatal("unnecessary savepoints", n-start)
	}
	many := make([]dashboard.Monitor, 129)
	for i := range many {
		many[i].Name = fmt.Sprintf("row%d", i)
	}
	many[128] = first
	if err := q.InsertManyWithoutIDs(ctx, many); err == nil {
		t.Fatal("duplicate across chunks")
	}
	veto := errors.New("veto")
	cfg.Hooks.After = func(context.Context, orm.DB, orm.Event) error { return veto }
	hooked := first.Query(orm.Open(pool, cfg).BindTx(tx))
	if err := hooked.InsertManyWithoutIDs(ctx, many[:1]); !errors.Is(err, veto) {
		t.Fatal(err)
	}
	if n := saves(); n != start+2 {
		t.Fatal("expected savepoints for chunks and hooks", n-start)
	}
	if n, err := q.Count(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// TestMySQLGeneratedBatch counts server inserts on an ordinary table and then
// installs a trigger that rewrites IDs and requires individual results.
func TestMySQLGeneratedBatch(t *testing.T) {
	_, table := mysqlWriter(t, false, false)
	pool, err := sql.Open("mysql", os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec("SET SESSION auto_increment_increment=7"); err != nil {
		t.Fatal(err)
	}
	q := orm.Open(pool, mysqlConfig(table)).Query[dashboard.Monitor]()
	count := func(pool *sql.DB) int {
		t.Helper()
		var name string
		var n int
		if err := pool.QueryRow("SHOW SESSION STATUS LIKE 'Com_insert'").Scan(&name, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if dsn := os.Getenv("ORM_MYSQL_LIMITED_DSN"); dsn != "" {
		limited, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer limited.Close()
		limited.SetMaxOpenConns(1)
		batch := make([]dashboard.Monitor, 32)
		for i := range batch {
			batch[i].Name = fmt.Sprintf("limited-%02d", i)
		}
		writer := orm.Open(limited, mysqlConfig(table)).Query[dashboard.Monitor]()
		before := count(limited)
		if err := writer.InsertMany(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
		if n := count(limited) - before; n != 1 {
			t.Fatal("limited writer inserts", n)
		}
		for _, row := range batch {
			if got, err := writer.ByID(t.Context(), row.ID); err != nil || got.Name != row.Name {
				t.Fatal(row, got, err)
			}
		}
	}
	for _, size := range []int{32, 129, 257} {
		rows := make([]dashboard.Monitor, size)
		for i := range rows {
			rows[i].Name = fmt.Sprintf("%03d-%03d '?🐬", size, size-i)
		}
		before := count(pool)
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
		if n := count(pool) - before; n != (size+127)/128 {
			t.Fatal(size, n)
		}
		for i, row := range rows {
			if i > 0 && row.ID-rows[i-1].ID != 7 {
				t.Fatal(i, row)
			}
			got, err := q.ByID(t.Context(), row.ID)
			if err != nil || got.Name != row.Name {
				t.Fatal(i, got, err)
			}
		}
	}
	// Non-strict sessions may truncate a long value even when the write succeeds.
	if _, err := pool.Exec("SET SESSION sql_mode=''"); err != nil {
		t.Fatal(err)
	}
	long := make([]dashboard.Monitor, 32)
	for i := range long {
		long[i].Name = fmt.Sprintf("%03d", i) + strings.Repeat("x", 120)
	}
	if err := q.InsertMany(t.Context(), long); err != nil {
		t.Fatal(err)
	}
	for _, row := range long {
		got, err := q.ByID(t.Context(), row.ID)
		if err != nil || got.Name != row.Name[:120] {
			t.Fatal(row, got, err)
		}
	}
	if _, err := pool.Exec("CREATE TRIGGER " + table + "_force BEFORE INSERT ON " + table + " FOR EACH ROW SET NEW.id=IF(NEW.name='forced',90001,NEW.id)"); err != nil {
		t.Fatal(err)
	}
	rows := make([]dashboard.Monitor, 32)
	for i := range rows {
		rows[i].Name = fmt.Sprint(i)
	}
	rows[15].Name = "forced"
	before := count(pool)
	if err := q.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if rows[15].ID != 90001 || count(pool)-before != len(rows) {
		t.Fatal(rows[15], count(pool)-before)
	}
}
