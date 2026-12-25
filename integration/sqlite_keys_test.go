package integration_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/sqlite"
)

// TestSQLiteBatchKeys checks alternate primary keys and a multi-chunk write.
func TestSQLiteBatchKeys(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"alias", "id INTEGER PRIMARY KEY, monitor_id INTEGER, status TEXT)"},
		{"descending", "id INTEGER PRIMARY KEY DESC DEFAULT (random()), monitor_id INTEGER, status TEXT)"},
		{"bigint", "id BIGINT PRIMARY KEY DEFAULT (random()), monitor_id INTEGER, status TEXT)"},
		{"without", "id INTEGER PRIMARY KEY DEFAULT (random()), monitor_id INTEGER, status TEXT) WITHOUT ROWID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, orm.SQLite)
			ddl := "CREATE TABLE mapped (" + tc.ddl
			if _, err := pool.Exec(ddl); err != nil {
				t.Fatal(err)
			}
			db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Table: func(string, string) (string, error) { return "mapped", nil }})
			q := dashboard.Check{}.Query(db)
			for _, n := range []int{1, 7, 8, 31, 32, 129} {
				rows := make([]dashboard.Check, n)
				for i := range rows {
					rows[i].MonitorID = int64(n*1000 + i)
				}
				if err := q.InsertMany(ctx, rows); err != nil {
					t.Fatal(err)
				}
				for _, row := range rows {
					got, err := q.ByID(ctx, row.ID)
					if err != nil || got.MonitorID != row.MonitorID {
						t.Fatal(row, got, err)
					}
				}
			}
		})
	}
}

// TestSQLiteBatchTrigger ensures the final failing row rolls back both direct and trigger inserts.
func TestSQLiteBatchTrigger(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	for _, ddl := range []string{
		"CREATE TEMP TRIGGER skip BEFORE INSERT ON checks WHEN NEW.status='skip' BEGIN SELECT RAISE(IGNORE); END",
		"CREATE TEMP TRIGGER gap AFTER INSERT ON checks WHEN NEW.status!='gap' BEGIN INSERT INTO checks(monitor_id,status) VALUES(0,'gap'); END",
	} {
		if _, err := pool.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	q := dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	rows := make([]dashboard.Check, 64)
	for i := range rows {
		rows[i].Status = fmt.Sprint(i)
	}
	rows[63].Status = "skip"
	if err := q.InsertMany(ctx, rows); err == nil {
		t.Fatal("suppressed insert")
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, row := range rows {
		if row.ID != 0 {
			t.Fatal(row)
		}
	}
	rows[63].Status = "ok"
	if err := q.InsertMany(ctx, rows); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if i > 0 && row.ID == rows[i-1].ID+1 {
			t.Fatal("expected a gap")
		}
		if got, err := q.ByID(ctx, row.ID); err != nil || got.Status != row.Status {
			t.Fatal(row, got, err)
		}
	}
}

// sqliteConnector exercises drivers that expose insert metadata through SQL only.
type sqliteConnector struct {
	base         driver.Driver
	dsn          string
	beforeInsert func()
	inserts      int
	queries      int
	reverse      bool
}

// Driver shares the fixture's SQLite implementation.
func (c *sqliteConnector) Driver() driver.Driver { return c.base }

// Connect wraps only the result interface on a dedicated in-memory database.
func (c *sqliteConnector) Connect(context.Context) (driver.Conn, error) {
	dsn := c.dsn
	if dsn == "" {
		dsn = ":memory:"
	}
	conn, err := c.base.Open(dsn)
	if err != nil {
		return nil, err
	}
	return &sqliteConn{conn, c}, nil
}

type sqliteConn struct {
	driver.Conn
	connector *sqliteConnector
}

// ExecContext hides driver-specific result metadata after executing the actual statement.
func (c *sqliteConn) ExecContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Result, error) {
	_, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, text, args)
	if len(args) > 0 {
		c.connector.inserts++
	}
	return driver.ResultNoRows, err
}

// QueryContext counts actual SQL and can reverse the readback before database/sql scans it.
func (c *sqliteConn) QueryContext(ctx context.Context, text string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.HasPrefix(text, "INSERT ") && c.connector.beforeInsert != nil {
		c.connector.beforeInsert()
		c.connector.beforeInsert = nil
	}
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, text, args)
	if err != nil || !strings.HasPrefix(text, "INSERT ") {
		return rows, err
	}
	c.connector.queries++
	if !c.connector.reverse {
		return rows, nil
	}
	var values [][]driver.Value
	for {
		pair := make([]driver.Value, len(rows.Columns()))
		if err := rows.Next(pair); err == io.EOF {
			break
		} else if err != nil {
			rows.Close()
			return nil, err
		}
		values = append(values, pair)
	}
	return &reversedKeys{rows, values}, nil
}

type reversedKeys struct {
	driver.Rows
	values [][]driver.Value
}

// Next deliberately violates positional readback to catch an accidental order dependency.
func (r *reversedKeys) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	last := len(r.values) - 1
	copy(dest, r.values[last])
	r.values = r.values[:last]
	return nil
}

// TestSQLiteResultFallback verifies exact keys without relying on driver result metadata.
func TestSQLiteResultFallback(t *testing.T) {
	connector := &sqliteConnector{base: poolFor(t, orm.SQLite).Driver()}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	if _, err := pool.Exec("CREATE TABLE checks(id INTEGER PRIMARY KEY,monitor_id INTEGER,status TEXT)"); err != nil {
		t.Fatal(err)
	}
	q := dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
	for _, size := range []int{32, 128, 129} {
		for _, kind := range []string{"identical", "number", "text"} {
			connector.reverse = kind != "identical"
			connector.queries = 0
			rows := make([]dashboard.Check, size)
			for i := range rows {
				if kind == "number" {
					rows[i].MonitorID = int64(size - i)
				}
				if kind == "text" {
					rows[i].Status = fmt.Sprintf("key-%d", size-i)
				}
			}
			if err := q.InsertMany(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			if connector.inserts != 0 || connector.queries != (size+127)/128 {
				t.Fatal(kind, size, connector.inserts, connector.queries)
			}
			for i, row := range rows {
				if size == 32 && kind == "identical" && row.ID != int64(i+1) {
					t.Fatal(i, row)
				}
				got, err := q.ByID(t.Context(), row.ID)
				if err != nil || got.Status != row.Status || got.MonitorID != row.MonitorID {
					t.Fatal(kind, i, row, got, err)
				}
			}
		}
	}
}

// TestSQLiteBatchCoincidence guards against treating a matching first ID as proof of a rowid alias.
func TestSQLiteBatchCoincidence(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE derived (id INTEGER GENERATED ALWAYS AS (monitor_id) STORED UNIQUE, monitor_id INTEGER, status TEXT)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Table: func(string, string) (string, error) { return "derived", nil }})
	rows := make([]dashboard.Check, 8)
	for i := range rows {
		rows[i].MonitorID = int64(1 + 3*i)
	}
	if err := (dashboard.Check{}).Query(db).InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID != r.MonitorID {
			t.Fatal(r)
		}
	}
}

// TestSQLiteBatchFirstSuppressed checks that an ignored insert never publishes a stale key.
func TestSQLiteBatchFirstSuppressed(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TEMP TRIGGER skip BEFORE INSERT ON checks WHEN NEW.status='skip' BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	rows := make([]dashboard.Check, 8)
	rows[0].Status = "skip"
	err := db.Transaction(ctx, func(tx orm.DB) error {
		return tx.Prepared(4, func(prepared orm.DB) error {
			q := dashboard.Check{}.Query(prepared)
			if err := q.Insert(ctx, &dashboard.Check{Status: "keep"}); err != nil {
				return err
			}
			if err := q.InsertMany(ctx, rows); err != sql.ErrNoRows {
				return fmt.Errorf("suppressed first row returned %v", err)
			}
			for _, r := range rows {
				if r.ID != 0 {
					return fmt.Errorf("leaked ID %d", r.ID)
				}
			}
			if n, err := q.Count(ctx); err != nil || n != 1 {
				return fmt.Errorf("expected one retained row, got %d with error %v", n, err)
			}
			rows[0].Status = "retry"
			return q.InsertMany(ctx, rows)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rows {
		if r.ID != int64(i+2) {
			t.Fatal(i, r)
		}
	}
}

// TestSQLiteBatchAffinity preserves writes when the stored key differs from the Go binding.
func TestSQLiteBatchAffinity(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TABLE converted(id INTEGER PRIMARY KEY, monitor_id TEXT, status INTEGER)"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Table: func(string, string) (string, error) { return "converted", nil }})
	q := db.Query[dashboard.Check]()
	for _, rows := range [][]dashboard.Check{
		{{MonitorID: 31, Status: "1"}, {MonitorID: 32, Status: "1"}},
		{{Status: "001"}, {Status: "002"}},
		{{MonitorID: 1, Status: "2"}, {MonitorID: 1, Status: "3"}, {MonitorID: 2, Status: "3"}},
	} {
		if err := q.InsertMany(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			got, err := q.ByID(t.Context(), row.ID)
			if err != nil || got.MonitorID != row.MonitorID || got.Status != strings.TrimLeft(row.Status, "0") {
				t.Fatal(row, got, err)
			}
		}
	}
}

// TestSQLiteBatchWAL commits a competing writer immediately before the first
// insert. A preceding schema read would leave the batch on a stale snapshot.
func TestSQLiteBatchWAL(t *testing.T) {
	path := t.TempDir() + "/checks.db?_pragma=busy_timeout(2000)"
	other, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var mode string
	if err := other.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
	if _, err := other.Exec("CREATE TABLE checks(id INTEGER PRIMARY KEY,monitor_id INTEGER,status TEXT)"); err != nil {
		t.Fatal(err)
	}
	connector := &sqliteConnector{base: other.Driver(), dsn: path, beforeInsert: func() {
		if _, err := other.Exec("INSERT INTO checks(monitor_id,status) VALUES(0,'other')"); err != nil {
			t.Fatal(err)
		}
	}}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	q := orm.Open(pool, orm.Config{Dialect: orm.SQLite}).Query[dashboard.Check]()
	rows := make([]dashboard.Check, 32)
	for i := range rows {
		rows[i].MonitorID = int64(i + 10)
	}
	if err := q.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if connector.queries != 1 {
		t.Fatal("expected one multi-row insert", connector.queries)
	}
	if n, err := q.Count(t.Context()); err != nil || n != 33 {
		t.Fatal(n, err)
	}
	for _, row := range rows {
		if got, err := q.ByID(t.Context(), row.ID); err != nil || got.MonitorID != row.MonitorID {
			t.Fatal(row, got, err)
		}
	}
}
