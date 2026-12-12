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
	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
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
	pool := sql.OpenDB(native.MySQLBatchConnector(connector))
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
func mysqlConfig(table string) native.Config {
	return native.Config{Dialect: native.MySQL, Table: func(string, string) (string, error) { return table, nil }}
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
	db := native.Open(pool, mysqlConfig(table))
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
	cfg.Policy = func(context.Context, native.Route) ([]native.Constraint, error) {
		return []native.Constraint{{Column: "last_status", Value: "up"}}, nil
	}
	err := native.Open(pool, cfg).Transaction(ctx, func(db native.DB) error {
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
		if err := q.InsertMany(ctx, rows); !errors.Is(err, native.ErrScope) {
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
		db := native.Open(pool, mysqlConfig(table))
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
