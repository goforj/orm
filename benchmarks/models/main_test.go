package main

import (
	"database/sql"
	"fmt"
	"os"
	"testing"
)

// TestModelOperations checks the Go clients without Docker or timing thresholds.
func TestModelOperations(t *testing.T) {
	fixture := string(must(os.ReadFile("fixture.sql")))
	const unchanged = "2000/2001000/0/0/0"
	cases := []struct {
		op    string
		sum   int64
		state string
	}{
		{"find", 15, unchanged},
		{"list", 207, unchanged},
		{"related", 217, unchanged},
		{"count", 5000, unchanged},
		{"insert", 10015, "2005/2011015/0/0/5"},
		{"update", 5, "2000/2001000/5/15/0"},
		{"delete", 5, "1995/2000985/0/0/0"},
	}
	for name, client := range map[string]func(*sql.DB) run{"raw": raw, "orm": native, "gorm": gormClient} {
		for _, tc := range cases {
			t.Run(name+"/"+tc.op, func(t *testing.T) {
				got := sample(client, tc.op, 5, fixture)
				if got["sum"] != tc.sum || got["state"] != tc.state {
					t.Fatalf("got %v, want checksum %d and state %s", got, tc.sum, tc.state)
				}
			})
		}
	}
}

// TestVerifyPage rejects partial hydration even when the final record looks correct.
func TestVerifyPage(t *testing.T) {
	for _, name := range []string{"short", "parent", "child", "missing", "unexpected"} {
		t.Run(name, func(t *testing.T) {
			page := make([]monitor, 20)
			for i := range page {
				id := int64(2*i + 1)
				page[i] = monitor{
					ID:         id,
					Name:       fmt.Sprintf("site-%d", id),
					Enabled:    true,
					LastStatus: "up",
					Checks:     []check{{2*id - 1, id, "up"}, {2 * id, id, "down"}},
				}
			}
			verifyPage(page, true)
			switch name {
			case "short":
				page = page[:19]
			case "parent":
				page[2].Enabled = false
			case "child":
				page[4].Checks[0].MonitorID = 1
			case "missing":
				page[8].Checks = nil
			}
			defer func() {
				if recover() == nil {
					t.Fatal("accepted incorrect page")
				}
			}()
			verifyPage(page, name != "unexpected")
		})
	}
}
