package main

import (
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
