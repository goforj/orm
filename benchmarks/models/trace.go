package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
)

// recorder is installed only in the untimed preflight. Normal runs use the original drivers.
type recorder struct {
	base       driver.Driver
	statements []string
}

// Connect keeps the fixture and every client on the same isolated connection.
func (r *recorder) Connect(context.Context) (driver.Conn, error) {
	c, err := r.base.Open(dsn)
	if err != nil {
		return nil, err
	}
	return &recordingConn{Conn: c, record: r}, nil
}

// recordingConn observes the SQL sent to the driver without changing the timed path.
type recordingConn struct {
	driver.Conn
	record *recorder
}

// CheckNamedValue preserves driver-specific arguments such as PostgreSQL arrays.
func (c *recordingConn) CheckNamedValue(arg *driver.NamedValue) error {
	if checker, ok := c.Conn.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(arg)
	}
	return driver.ErrSkip
}

// recordSQL ignores requests that database/sql retries as prepared statements.
func (c *recordingConn) recordSQL(query string, err error) {
	if err == nil {
		c.record.statements = append(c.record.statements, strings.TrimSpace(query))
	}
}

// QueryContext captures direct reads and writes that return generated IDs.
func (c *recordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	q, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := q.QueryContext(ctx, query, args)
	c.recordSQL(query, err)
	return rows, err
}

// ExecContext counts successful writes once even when the driver requests a prepare.
func (c *recordingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	e, ok := c.Conn.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	result, err := e.ExecContext(ctx, query, args)
	c.recordSQL(query, err)
	return result, err
}

// Prepare preserves the text for drivers that execute parameters through a statement.
func (c *recordingConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, err
	}
	return &recordingStmt{stmt, c, query}, nil
}

type recordingStmt struct {
	driver.Stmt
	conn  *recordingConn
	query string
}

// CheckNamedValue gives the statement first choice, matching database/sql.
func (s *recordingStmt) CheckNamedValue(arg *driver.NamedValue) error {
	if checker, ok := s.Stmt.(driver.NamedValueChecker); ok {
		return checker.CheckNamedValue(arg)
	}
	return s.conn.CheckNamedValue(arg)
}

// Exec records executions rather than the number of times a statement was prepared.
func (s *recordingStmt) Exec(args []driver.Value) (driver.Result, error) {
	result, err := s.Stmt.Exec(args)
	s.conn.recordSQL(s.query, err)
	return result, err
}

// Query captures prepared reads, including repeated queries in the mixed workload.
func (s *recordingStmt) Query(args []driver.Value) (driver.Rows, error) {
	rows, err := s.Stmt.Query(args)
	s.conn.recordSQL(s.query, err)
	return rows, err
}

// traceClient checks one complete cycle of each operation against a fresh fixture.
func traceClient(client, fixture string, ops []string) map[string][]string {
	pool := must(sql.Open(driverName, dsn))
	defer pool.Close()
	trace := &recorder{base: pool.Driver()}
	db := sql.OpenDB(trace)
	defer db.Close()
	db.SetMaxOpenConns(1)
	must(db.Exec(fixture))
	fn, closeClient := openClient(client, db)
	defer closeClient()
	out := map[string][]string{}
	for i, op := range ops {
		trace.statements = nil
		if op == "mixed" {
			cycle := mixed(fn)
			for i := int64(1); i <= 5; i++ {
				cycle(op, i, true)
			}
		} else {
			fn(op, 1, true)
		}
		if len(trace.statements) == 0 {
			panic(fmt.Sprintf("%s %s did not issue SQL", client, op))
		}
		out[op] = trace.statements
		must(db.Exec(dropTables))
		if i+1 < len(ops) {
			must(db.Exec(fixture))
		}
	}
	return out
}

// Driver supplies the original driver identity to database/sql.
func (r *recorder) Driver() driver.Driver { return r.base }
