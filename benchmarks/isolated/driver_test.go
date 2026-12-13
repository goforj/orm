// Package isolated measures client work without a database server or network.
package isolated

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/goforj/orm"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// fixture stores immutable driver values so database/sql still performs real scans.
type fixture struct {
	monitors, checks, notes table
	record                  func(string, int)
}

// table holds a complete result set shared across iterations and workers.
type table struct {
	columns []string
	rows    [][]driver.Value
}

// dataset fixes the fanout independently of the client being timed.
func dataset(count, width, depth int) *fixture {
	f := &fixture{
		monitors: table{columns: []string{"id", "name", "enabled", "last_status", "owner_id"}},
		checks:   table{columns: []string{"id", "monitor_id", "status"}},
		notes:    table{columns: []string{"id", "owner_id", "owner_kind", "body"}},
	}
	for i := range int64(count) {
		f.monitors.rows = append(f.monitors.rows, []driver.Value{i + 1, "api", true, "up", nil})
		if depth < 2 {
			continue
		}
		for j := range int64(width) {
			id := i*int64(width) + j + 1
			f.checks.rows = append(f.checks.rows, []driver.Value{id, i + 1, "ok"})
			if depth == 3 {
				for k := range int64(width) {
					f.notes.rows = append(f.notes.rows, []driver.Value{(id-1)*int64(width) + k + 1, id, "check", "ready"})
				}
			}
		}
	}
	return f
}

// connection needs no mutable state because every query gets its own cursor.
type connection struct{ *fixture }

// Connect avoids global driver registration across independent test cases.
func (f *fixture) Connect(context.Context) (driver.Conn, error) { return &connection{f}, nil }

// Driver supplies the required driver identity for sql.OpenDB.
func (f *fixture) Driver() driver.Driver { return f }

// Open rejects DSNs because this fixture must never reach a real database.
func (f *fixture) Open(string) (driver.Conn, error) { return nil, driver.ErrSkip }

// Close has no external resources to release.
func (c *connection) Close() error { return nil }

// Begin rejects unexpected transaction overhead in the client comparison.
func (c *connection) Begin() (driver.Tx, error) { return nil, errors.New("unexpected transaction") }

// Prepare rejects clients that silently opt into statement caching.
func (c *connection) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected preparation")
}

// cursor owns the current position but never modifies the fixture.
type cursor struct{ table }

// Columns supplies the metadata used by GORM's field mapper.
func (r *cursor) Columns() []string { return r.columns }

// Close allows early termination of a single-row lookup.
func (r *cursor) Close() error { return nil }

// Next copies the same precomputed values for each client.
func (r *cursor) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

// QueryContext routes known result shapes without interpreting SQL predicates.
func (c *connection) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if c.record != nil {
		c.record(q, len(args))
	}
	switch {
	case strings.Contains(q, " JOIN "):
		return &cursor{table{columns: []string{"id", "name", "enabled", "last_status", "owner_id", "id", "monitor_id", "status"}}}, nil
	case strings.Contains(q, "monitors") && len(c.monitors.rows) == 0:
		return &cursor{table{columns: c.monitors.columns[:2]}}, nil
	case strings.Contains(q, "monitors"):
		return &cursor{c.monitors}, nil
	case strings.Contains(q, "checks"):
		return &cursor{c.checks}, nil
	case strings.Contains(q, "notes"):
		return &cursor{c.notes}, nil
	default:
		return nil, fmt.Errorf("unexpected query %q", q)
	}
}

// ExecContext isolates update dispatch without mutating data visible to readers.
func (c *connection) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if !strings.HasPrefix(q, "UPDATE ") || !strings.Contains(q, "monitors") || len(args) != 2 {
		return nil, fmt.Errorf("unexpected update %q", q)
	}
	if c.record != nil {
		c.record(q, len(args))
	}
	return driver.RowsAffected(1), nil
}

// clients use one pool and the same MySQL placeholder convention.
type clients struct {
	ctx    context.Context
	pool   *sql.DB
	native orm.DB
	g      *gorm.DB
}

// open excludes schema discovery, pool setup and driver initialization from measurements.
func open(t testing.TB, f *fixture) clients {
	t.Helper()
	pool := sql.OpenDB(f)
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxIdleConns(32)
	g, err := gorm.Open(mysql.New(mysql.Config{Conn: pool, SkipInitializeWithVersion: true}), &gorm.Config{SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	return clients{t.Context(), pool, orm.Open(pool, orm.Config{Dialect: orm.MySQL}), g.WithContext(t.Context())}
}
