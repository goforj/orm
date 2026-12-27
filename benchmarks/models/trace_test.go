package main

import (
	"database/sql/driver"
	"os"
	"strings"
	"testing"
)

// TestClientStatements guards against hidden per-row queries and counts a complete mix cycle.
func TestClientStatements(t *testing.T) {
	fixture := string(must(os.ReadFile("fixture.sql")))
	ops := []string{"find", "list", "related", "nested", "count", "insert", "update", "mixed", "delete"}
	for _, client := range []string{"raw", "orm", "gorm", "laravel", "bun", "ent"} {
		t.Run(client, func(t *testing.T) {
			statements := traceClient(client, fixture, ops)
			for _, op := range ops {
				want := 1
				switch op {
				case "mixed":
					want = 5
				case "nested":
					want = 3
				case "related":
					want = 2
				}
				if len(statements[op]) != want {
					t.Errorf("%s: expected %d statements, got %q", op, want, statements[op])
				}
			}
			for i, sql := range statements["mixed"] {
				verb := "SELECT"
				if i == 4 {
					verb = "UPDATE"
				}
				if !strings.HasPrefix(strings.ToUpper(sql), verb) {
					t.Errorf("statement %d: want %s, got %q", i, verb, sql)
				}
			}
		})
	}
}

// arrayConn represents a PostgreSQL connection that accepts array bindings.
type arrayConn struct{ driver.Conn }

// CheckNamedValue preserves arrays that the default SQL converter would reject.
func (arrayConn) CheckNamedValue(*driver.NamedValue) error { return nil }

// bindingStmt distinguishes a statement override from the connection fallback.
type bindingStmt struct{ driver.Stmt }

// CheckNamedValue returns a sentinel that the recorder must forward unchanged.
func (bindingStmt) CheckNamedValue(*driver.NamedValue) error { return driver.ErrRemoveArgument }

// TestTraceBindings checks dispatch before PostgreSQL eager loads reach the driver.
func TestTraceBindings(t *testing.T) {
	arg := driver.NamedValue{Ordinal: 1, Value: []any{int64(1), int64(3)}}
	conn := &recordingConn{}
	stmt := &recordingStmt{conn: conn}
	if conn.CheckNamedValue(&arg) != driver.ErrSkip || stmt.CheckNamedValue(&arg) != driver.ErrSkip {
		t.Fatal("expected database/sql conversion")
	}
	conn.Conn = arrayConn{}
	if conn.CheckNamedValue(&arg) != nil || stmt.CheckNamedValue(&arg) != nil {
		t.Fatal("lost driver support for array bindings")
	}
	stmt.Stmt = bindingStmt{}
	if stmt.CheckNamedValue(&arg) != driver.ErrRemoveArgument {
		t.Fatal("ignored statement checker")
	}
}
