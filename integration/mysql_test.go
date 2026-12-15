package integration_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

const mysqlMonitorDDL = " (id BIGINT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(120) UNIQUE, enabled BOOLEAN, last_status VARCHAR(40), owner_id BIGINT) ENGINE=InnoDB"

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
	if _, err := pool.Exec("CREATE TABLE " + table + mysqlMonitorDDL); err != nil {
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
		before := mysqlInsertCount(t, limited)
		if err := writer.InsertMany(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
		if n := mysqlInsertCount(t, limited) - before; n != 1 {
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
		before := mysqlInsertCount(t, pool)
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
		if n := mysqlInsertCount(t, pool) - before; n != (size+127)/128 {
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
	// Keep the trigger test independent of the non-strict fallback.
	if _, err := pool.Exec("SET SESSION sql_mode='STRICT_ALL_TABLES'"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("CREATE TRIGGER " + table + "_force BEFORE INSERT ON " + table + " FOR EACH ROW SET NEW.id=IF(NEW.name='forced',90001,NEW.id)"); err != nil {
		t.Fatal(err)
	}
	rows := make([]dashboard.Monitor, 32)
	for i := range rows {
		rows[i].Name = fmt.Sprint(i)
	}
	rows[15].Name = "forced"
	before := mysqlInsertCount(t, pool)
	if err := q.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if rows[15].ID != 90001 || mysqlInsertCount(t, pool)-before != len(rows) {
		t.Fatal(rows[15], mysqlInsertCount(t, pool)-before)
	}
}

// mysqlInsertCount distinguishes one multi-row insert from a command containing many statements.
func mysqlInsertCount(t *testing.T, pool *sql.DB) int {
	t.Helper()
	var name string
	var n int
	if err := pool.QueryRow("SHOW SESSION STATUS LIKE 'Com_insert'").Scan(&name, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMySQLBulkNull guards against non-strict multi-row inserts turning a
// rejected NULL into a stored zero. Check both permanent and temporary tables.
func TestMySQLBulkNull(t *testing.T) {
	_, table := mysqlWriter(t, false, false)
	pool, err := sql.Open("mysql", os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	for _, stmt := range []string{"SET SESSION sql_mode=''", "ALTER TABLE " + table + " MODIFY owner_id BIGINT NOT NULL", "CREATE TEMPORARY TABLE private_batch LIKE " + table} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{table, "private_batch"} {
		db := orm.Open(pool, mysqlConfig(target))
		q := db.Query[dashboard.Monitor]()
		cols := []string{"name", "owner_id"}
		assigned := orm.Model[dashboard.Monitor]{
			Name: target, Columns: cols, InsertColumns: cols, Keys: []string{"name"},
			Values: func(m *dashboard.Monitor, args []any) { args[0], args[1] = m.Name, m.OwnerID },
		}
		writers := []struct {
			name   string
			insert func(context.Context, []dashboard.Monitor) error
		}{
			{"generated", q.InsertMany},
			{"without IDs", q.InsertManyWithoutIDs},
			{"assigned", assigned.Query(db).InsertMany},
			{"append", orm.AppendOnly(db, &assigned).InsertMany},
		}
		for _, writer := range writers {
			for _, size := range []int{1, 2, 11, 12, 32, 129, 130} {
				rows := make([]dashboard.Monitor, size)
				for i := range rows {
					rows[i] = dashboard.Monitor{Name: fmt.Sprint(i), OwnerID: new(int64(i + 1))}
				}
				rows[size-1].OwnerID = nil
				var failure *mysql.MySQLError
				if err := writer.insert(t.Context(), rows); !errors.As(err, &failure) || failure.Number != 1048 {
					t.Fatalf("%s %s size %d expected NULL rejection, got %v", target, writer.name, size, err)
				}
				for _, row := range rows {
					if row.ID != 0 {
						t.Fatal("published key", row.ID)
					}
				}
				if n, err := q.Count(t.Context()); err != nil || n != 0 {
					t.Fatal("stored rows", n, err)
				}
			}
		}
	}
}

// TestMySQLBatchNullSavepoint preserves earlier work when the caller handles
// an error from a non-strict batch and commits the surrounding transaction.
func TestMySQLBatchNullSavepoint(t *testing.T) {
	pool, table := mysqlWriter(t, false, false)
	ctx := t.Context()
	if _, err := pool.Exec("ALTER TABLE " + table + " MODIFY owner_id BIGINT NOT NULL"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("SET SESSION sql_mode=''"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, mysqlConfig(table))
	err := db.Transaction(ctx, func(tx orm.DB) error {
		q := tx.Query[dashboard.Monitor]()
		first := dashboard.Monitor{Name: "first", OwnerID: new(int64(5))}
		if err := q.Insert(ctx, &first); err != nil {
			return err
		}
		rows := []dashboard.Monitor{{Name: "valid", OwnerID: new(int64(6))}, {Name: "invalid"}}
		var failure *mysql.MySQLError
		if err := q.InsertManyWithoutIDs(ctx, rows); !errors.As(err, &failure) || failure.Number != 1048 {
			return fmt.Errorf("expected NULL rejection, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query[dashboard.Monitor]().All(ctx)
	if err != nil || len(rows) != 1 || rows[0].Name != "first" {
		t.Fatal(rows, err)
	}
}

type competingWriter struct {
	driver.Connector
	afterInsert func() error
	beforeQuery func(string) error
}

// Connect keeps the real driver and injects a second commit at the readback boundary.
func (c competingWriter) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return competingConn{conn, c.afterInsert, c.beforeQuery}, nil
}

type competingConn struct {
	driver.Conn
	afterInsert func() error
	beforeQuery func(string) error
}

// ExecContext makes the race deterministic without timing assumptions.
func (c competingConn) ExecContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Result, error) {
	res, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, text, args)
	if err == nil && strings.HasPrefix(text, "INSERT INTO ") {
		err = c.afterInsert()
	}
	return res, err
}

// QueryContext interleaves the same competing commit before the caller
// consumes MariaDB's INSERT RETURNING result.
func (c competingConn) QueryContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Rows, error) {
	if c.beforeQuery != nil {
		if err := c.beforeQuery(text); err != nil {
			return nil, err
		}
	}
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, text, args)
	if err == nil && strings.HasPrefix(text, "INSERT INTO ") {
		if err := c.afterInsert(); err != nil {
			rows.Close()
			return nil, err
		}
	}
	return rows, err
}

// TestMySQLBulkChecks uses a shared table with duplicate values and no
// unique business key. The second writer commits before every ID lookup.
func TestMySQLBulkChecks(t *testing.T) {
	other, table := mysqlWriter(t, true, true)
	if _, err := other.Exec("ALTER TABLE " + table + " DROP COLUMN name, DROP COLUMN enabled, DROP COLUMN last_status, DROP COLUMN owner_id, ADD monitor_id BIGINT NOT NULL, ADD status VARCHAR(40) NOT NULL"); err != nil {
		t.Fatal(err)
	}
	cfg, err := mysql.ParseDSN(os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.InterpolateParams = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	pool := sql.OpenDB(competingWriter{Connector: connector, afterInsert: func() error {
		writes++
		_, err := other.Exec("INSERT INTO " + table + "(monitor_id,status) VALUES (999,'other')")
		return err
	}})
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec("SET SESSION auto_increment_increment=7"); err != nil {
		t.Fatal(err)
	}
	q := orm.Open(pool, mysqlConfig(table)).Query[dashboard.Check]()
	for _, size := range []int{32, 128, 257} {
		rows := make([]dashboard.Check, size)
		for i := range rows {
			rows[i] = dashboard.Check{MonitorID: int64(i%7 + 1), Status: fmt.Sprint(i % 3)}
		}
		writes = 0
		before := mysqlInsertCount(t, pool)
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(size, err)
		}
		if n := mysqlInsertCount(t, pool) - before; n != (size+127)/128 || writes != n {
			t.Fatal(size, n, writes)
		}
		seen := map[int64]bool{}
		for _, row := range rows {
			if seen[row.ID] || row.ID == 0 {
				t.Fatal(row)
			}
			seen[row.ID] = true
			if got, err := q.ByID(t.Context(), row.ID); err != nil || got.MonitorID != row.MonitorID || got.Status != row.Status {
				t.Fatal(row, got, err)
			}
		}
	}
	// A one-shot isolation override is invisible in SHOW SESSION VARIABLES.
	if _, err := pool.Exec("SET TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	writer := orm.Open(pool, mysqlConfig(table)).BindTx(tx).Query[dashboard.Check]()
	rows := make([]dashboard.Check, 32)
	for i := range rows {
		rows[i] = dashboard.Check{MonitorID: int64(i + 50), Status: "override"}
	}
	writes = 0
	if err := writer.InsertMany(t.Context(), rows); err != nil {
		t.Fatal("read committed", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if writes != 1 {
		t.Fatal("expected one competing commit", writes)
	}
	for _, row := range rows {
		if got, err := q.ByID(t.Context(), row.ID); err != nil || got.MonitorID != row.MonitorID {
			t.Fatal(row, got, err)
		}
	}
	var n int
	if err := other.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE status='override'").Scan(&n); err != nil || n != len(rows) {
		t.Fatal("repeated an insert", n, err)
	}

	checkMySQLBatchEncoders(t, pool, table)
}

// checkMySQLBatchEncoders verifies that even indirect custom bindings run
// exactly once when concurrent writes would otherwise require a retry.
func checkMySQLBatchEncoders(t *testing.T, pool *sql.DB, table string) {
	t.Helper()
	type entry struct {
		id    int64
		value *encodedTenant
	}
	if _, err := pool.Exec("SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"direct", "pointer", "interface"} {
		model := orm.Model[entry]{
			Name: table, Columns: []string{"id", "monitor_id", "status"},
			ID: func(r *entry) *int64 { return &r.id },
			Values: func(r *entry, args []any) {
				switch kind {
				case "direct":
					args[0] = r.value
				case "pointer":
					args[0] = &r.value
				case "interface":
					var indirect any = r.value
					args[0] = &indirect
				}
				args[1] = kind
			},
		}
		rows := make([]entry, 32)
		for i := range rows {
			rows[i].value = &encodedTenant{}
		}
		q := model.Query(orm.Open(pool, orm.Config{Dialect: orm.MySQL}))
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(kind, err)
		}
		for _, row := range rows {
			if row.id == 0 || row.value.calls != 1 {
				t.Fatal(kind, row.id, row.value.calls)
			}
		}
	}
}

// TestMySQLBatchDeadlock makes the smaller transaction the deadlock victim.
// Continuing on that connection after server rollback can autocommit every row.
func TestMySQLBatchDeadlock(t *testing.T) {
	_, table := mysqlWriter(t, false, false)
	_, gate := mysqlWriter(t, false, false)
	pool, err := sql.Open("mysql", os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	for _, stmt := range []string{
		"INSERT INTO " + gate + " (name) VALUES ('gate')",
		"INSERT INTO " + table + " (name) VALUES ('a'),('b'),('c'),('d'),('e'),('f'),('g'),('h'),('i'),('j')",
	} {
		if _, err := pool.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE "+gate+" SET enabled=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	blocker, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, "UPDATE "+table+" SET enabled=1,name=CONCAT('changed',name)"); err != nil {
		t.Fatal(err)
	}
	other := make(chan error, 1)
	go func() {
		if _, err := blocker.ExecContext(ctx, "UPDATE "+gate+" SET enabled=0 WHERE id=1"); err != nil {
			other <- err
			return
		}
		other <- blocker.Commit()
	}()
	rows := make([]dashboard.Monitor, 32)
	for i := range rows {
		rows[i].Name = fmt.Sprintf("rollback-%d", i)
	}
	q := orm.Open(pool, mysqlConfig(table)).BindTx(tx).Query[dashboard.Monitor]()
	err = q.InsertMany(ctx, rows)
	rollback := tx.Rollback()
	otherErr := <-other
	var stored int
	if e := pool.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE name LIKE 'rollback-%'").Scan(&stored); e != nil {
		t.Fatal(e)
	}
	var failure *mysql.MySQLError
	if !errors.As(err, &failure) || failure.Number != 1213 || rollback != nil || otherErr != nil || stored != 0 {
		t.Fatalf("insert %v, rollback %v, competing writer %v, persisted %d", err, rollback, otherErr, stored)
	}
	for _, row := range rows {
		if row.ID != 0 {
			t.Fatal("published key", row.ID)
		}
	}
}

// TestMySQLBatchEmptyTable synchronizes writers after the metadata checks.
// A locking read on the empty index would block both inserts at this point.
func TestMySQLBatchEmptyTable(t *testing.T) {
	_, table := mysqlWriter(t, false, false)
	pool, err := sql.Open("mysql", os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	db := orm.Open(pool, mysqlConfig(table))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ready := make(chan struct{}, 2)
	start := make(chan struct{})
	done := make(chan error, 2)
	for writer := range 2 {
		go func() {
			first := true
			model := orm.Model[dashboard.Monitor]{
				Name: table, Columns: []string{"id", "name"},
				ID: func(row *dashboard.Monitor) *int64 { return &row.ID },
				Values: func(row *dashboard.Monitor, args []any) {
					if first {
						first = false
						ready <- struct{}{}
						select {
						case <-start:
						case <-ctx.Done():
						}
					}
					args[0] = row.Name
				},
			}
			rows := make([]dashboard.Monitor, 12)
			for i := range rows {
				rows[i].Name = fmt.Sprintf("%d:%d", writer, i)
			}
			done <- db.TransactionWith(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(tx orm.DB) error {
				return model.Query(tx).InsertMany(ctx, rows)
			})
		}()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-done:
			t.Fatal("writer exited before binding", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if n, err := db.Query[dashboard.Monitor]().Count(ctx); err != nil || n != 24 {
		t.Fatal(n, err)
	}
}

// TestMySQLBatchAccess keeps exact single inserts available through writable
// views and to writers that cannot read back a group of generated keys.
func TestMySQLBatchAccess(t *testing.T) {
	owner, table := mysqlWriter(t, false, false)
	view := table + "_view"
	if _, err := owner.Exec("CREATE VIEW " + view + " AS SELECT * FROM " + table); err != nil {
		t.Fatal(err)
	}
	defer owner.Exec("DROP VIEW " + view)
	for _, tc := range []struct{ target, dsn string }{
		{view, "ORM_MYSQL_DSN"}, {table, "ORM_MYSQL_INSERT_DSN"},
	} {
		if os.Getenv(tc.dsn) == "" {
			continue
		}
		pool, err := sql.Open("mysql", os.Getenv(tc.dsn))
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		pool.SetMaxOpenConns(1)
		q := orm.Open(pool, mysqlConfig(tc.target)).Query[dashboard.Monitor]()
		rows := make([]dashboard.Monitor, 12)
		for i := range rows {
			rows[i].Name = fmt.Sprintf("%s:%d", tc.target, i)
		}
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(tc.dsn, err)
		}
		for _, row := range rows {
			var name string
			if err := owner.QueryRow("SELECT name FROM "+table+" WHERE id=?", row.ID).Scan(&name); err != nil || name != row.Name {
				t.Fatal(row, name, err)
			}
		}
	}
}

// TestMySQLBatchProbeErrors distinguishes a failed metadata read from an
// unsupported table. Losing the first error can cause writes after rollback.
func TestMySQLBatchProbeErrors(t *testing.T) {
	_, table := mysqlWriter(t, false, false)
	cfg, err := mysql.ParseDSN(os.Getenv("ORM_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("interrupted probe")
	var fail string
	pool := sql.OpenDB(competingWriter{Connector: connector, afterInsert: func() error { return errors.New("unexpected insert") }, beforeQuery: func(query string) error {
		if strings.HasPrefix(query, fail) {
			return failure
		}
		return nil
	}})
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	q := orm.Open(pool, mysqlConfig(table)).Query[dashboard.Monitor]()
	rows := make([]dashboard.Monitor, 12)
	for i := range rows {
		rows[i].Name = fmt.Sprint(i)
	}
	for _, prefix := range []string{"SELECT @@SESSION.sql_mode", "SELECT `id` FROM", "SHOW COLUMNS", "SHOW CREATE TABLE", "SHOW TRIGGERS"} {
		fail = prefix
		if err := q.InsertMany(t.Context(), rows); !errors.Is(err, failure) {
			t.Fatal(prefix, err)
		}
	}
	fail = "SELECT @@SESSION.sql_mode"
	if err := q.InsertManyWithoutIDs(t.Context(), rows); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if n := mysqlInsertCount(t, pool); n != 0 {
		t.Fatal("attempted writes after probe failure", n)
	}
}

// TestMySQLBatchTemporaryAccess verifies both sides of a temporary table
// shadowing a permanent table with a trigger the writer cannot inspect.
func TestMySQLBatchTemporaryAccess(t *testing.T) {
	dsn := os.Getenv("ORM_MYSQL_APP_DSN")
	if dsn == "" {
		t.Skip("requires disposable application writer")
	}
	owner, table := mysqlWriter(t, false, false)
	// The forced ID must sort before the first generated ID so a positional
	// assignment cannot accidentally pass when the trigger is invisible.
	if _, err := owner.Exec("ALTER TABLE " + table + " AUTO_INCREMENT=100000"); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec("CREATE TRIGGER " + table + "_id BEFORE INSERT ON " + table + " FOR EACH ROW SET NEW.id=IF(NEW.name='row-7',90001,NEW.id)"); err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	ctx := t.Context()
	q := orm.Open(pool, mysqlConfig(table)).Query[dashboard.Monitor]()
	insert := func(size int) []dashboard.Monitor {
		t.Helper()
		rows := make([]dashboard.Monitor, size)
		for i := range rows {
			rows[i].Name = fmt.Sprintf("row-%d", i)
		}
		if err := q.InsertMany(ctx, rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if _, err := pool.Exec("CREATE TEMPORARY TABLE " + table + mysqlMonitorDDL); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{32, 128, 257} {
		before := mysqlInsertCount(t, pool)
		rows := insert(size)
		count := mysqlInsertCount(t, pool) - before
		t.Logf("temporary table, %d rows, %d inserts", size, count)
		if count != (size+127)/128 {
			t.Errorf("got %d inserts for %d rows", count, size)
		}
		stored, err := q.All(ctx)
		if err != nil || len(stored) != size {
			t.Fatal(len(stored), err)
		}
		names := make(map[int64]string, size)
		for _, row := range stored {
			names[row.ID] = row.Name
		}
		for _, row := range rows {
			if names[row.ID] != row.Name {
				t.Fatal(row, names[row.ID])
			}
		}
		if _, err := pool.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec("DROP TEMPORARY TABLE " + table); err != nil {
		t.Fatal(err)
	}
	before := mysqlInsertCount(t, pool)
	rows := insert(32)
	if n := mysqlInsertCount(t, pool) - before; n != len(rows) {
		t.Fatalf("got %d inserts with an invisible trigger", n)
	}
	if rows[7].ID != 90001 {
		t.Fatal("wrong trigger-assigned key", rows[7].ID)
	}
	for i := range rows {
		rows[i] = dashboard.Monitor{Name: fmt.Sprintf("no-id-%d", i)}
	}
	before = mysqlInsertCount(t, pool)
	if err := q.InsertManyWithoutIDs(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if n := mysqlInsertCount(t, pool) - before; n != 1 {
		t.Fatalf("got %d inserts without ID readback", n)
	}
	if count, err := q.Count(ctx); err != nil || count != 64 {
		t.Fatal(count, err)
	}
}
