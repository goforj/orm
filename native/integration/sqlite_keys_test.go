package integration_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"testing"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
)

// TestSQLiteBatchKeys checks both sides of the threshold and tables where rowid is unrelated.
func TestSQLiteBatchKeys(t *testing.T) {
	for _, tc := range []struct{ name, ddl string }{
		{"alias", "id INTEGER PRIMARY KEY, monitor_id INTEGER, status TEXT)"},
		{"descending", "id INTEGER PRIMARY KEY DESC DEFAULT (random()), monitor_id INTEGER, status TEXT)"},
		{"bigint", "id BIGINT PRIMARY KEY DEFAULT (random()), monitor_id INTEGER, status TEXT)"},
		{"without", "id INTEGER PRIMARY KEY DEFAULT (random()), monitor_id INTEGER, status TEXT) WITHOUT ROWID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, native.SQLite)
			ddl := "CREATE TABLE mapped (" + tc.ddl
			if _, err := pool.Exec(ddl); err != nil {
				t.Fatal(err)
			}
			db := native.Open(pool, native.Config{Dialect: native.SQLite, Table: func(string, string) (string, error) { return "mapped", nil }})
			q := dashboard.Check{}.Query(db)
			for _, n := range []int{31, 32, 129} {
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
	pool := poolFor(t, native.SQLite)
	for _, ddl := range []string{
		"CREATE TEMP TRIGGER skip BEFORE INSERT ON checks WHEN NEW.status='skip' BEGIN SELECT RAISE(IGNORE); END",
		"CREATE TEMP TRIGGER gap AFTER INSERT ON checks WHEN NEW.status!='gap' BEGIN INSERT INTO checks(monitor_id,status) VALUES(0,'gap'); END",
	} {
		if _, err := pool.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	q := dashboard.Check{}.Query(native.Open(pool, native.Config{Dialect: native.SQLite}))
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
	base    driver.Driver
	inserts int
}

// Driver shares the fixture's SQLite implementation.
func (c *sqliteConnector) Driver() driver.Driver { return c.base }

// Connect wraps only the result interface on a dedicated in-memory database.
func (c *sqliteConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.base.Open(":memory:")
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

// TestSQLiteResultFallback verifies keys are read from the same connection without replay.
func TestSQLiteResultFallback(t *testing.T) {
	connector := &sqliteConnector{base: poolFor(t, native.SQLite).Driver()}
	pool := sql.OpenDB(connector)
	defer pool.Close()
	if _, err := pool.Exec("CREATE TABLE checks(id INTEGER PRIMARY KEY,monitor_id INTEGER,status TEXT)"); err != nil {
		t.Fatal(err)
	}
	rows := make([]dashboard.Check, 32)
	q := dashboard.Check{}.Query(native.Open(pool, native.Config{Dialect: native.SQLite}))
	if err := q.InsertMany(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	if connector.inserts != 31 {
		t.Fatal(connector.inserts)
	}
	for i, row := range rows {
		if row.ID != int64(i+1) {
			t.Fatal(i, row)
		}
	}
}
