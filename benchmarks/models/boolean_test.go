package main

import (
	"database/sql"
	"os"
	"strings"
	"testing"
)

// TestBooleanCount checks both predicates through the existing trace and sample paths.
func TestBooleanCount(t *testing.T) {
	fixture := string(must(os.ReadFile("fixture.sql")))
	for _, client := range []string{"orm", "orm-fixed", "raw", "raw-fixed"} {
		t.Run(client, func(t *testing.T) {
			trace := traceClient(client, fixture, []string{"count"})["count"]
			if len(trace) != 1 {
				t.Fatal(trace)
			}
			fixed := strings.HasSuffix(client, "-fixed")
			if strings.Contains(trace[0], "?") == fixed {
				t.Fatal(trace)
			}
			if fixed && !strings.HasSuffix(trace[0], " = 1") {
				t.Fatal(trace)
			}
			got := sample(client, "count", 10, fixture, dsn, nil)
			if got["sum"] != int64(10000) || got["state"] != "2000/2001000/0/0/0" || got["allocs"].(uint64) == 0 || got["bytes"].(uint64) == 0 {
				t.Fatal(got)
			}
		})
	}
}

// TestFixedBooleanCountRejectsOtherWorkloads keeps diagnostic arms count-only.
func TestFixedBooleanCountRejectsOtherWorkloads(t *testing.T) {
	for _, client := range []string{"orm-fixed", "raw-fixed"} {
		t.Run(client, func(t *testing.T) {
			db := must(sql.Open(driverName, dsn))
			defer db.Close()
			fn, closeClient := openClient(client, db)
			defer closeClient()
			defer func() {
				if recover() == nil {
					t.Fatal("accepted non-count operation")
				}
			}()
			fn("find", 1, true)
		})
	}
}

// TestRawFixedPostgresLiteral checks the PostgreSQL branch using SQLite's TRUE support.
func TestRawFixedPostgresLiteral(t *testing.T) {
	previous := pg
	pg = true
	defer func() { pg = previous }()
	fixture := string(must(os.ReadFile("fixture.sql")))
	trace := traceClient("raw-fixed", fixture, []string{"count"})["count"]
	if len(trace) != 1 || trace[0] != "SELECT COUNT(*) FROM posts WHERE published = TRUE" {
		t.Fatal(trace)
	}
	got := sample("raw-fixed", "count", 10, fixture, dsn, nil)
	if got["sum"] != int64(10000) || got["state"] != "2000/2001000/0/0/0" {
		t.Fatal(got)
	}
}
