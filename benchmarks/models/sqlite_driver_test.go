package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestSQLiteDriverSelection rejects registration names and unsupported module paths.
func TestSQLiteDriverSelection(t *testing.T) {
	for _, test := range []struct{ module, name string }{
		{"", "sqlite3"},
		{"github.com/mattn/go-sqlite3", "sqlite3"},
		{"goforj.dev/sqlite", "goforj-sqlite"},
	} {
		name, err := sqliteDriverName(test.module)
		if err != nil || name != test.name {
			t.Fatalf("%q: got %q, %v", test.module, name, err)
		}
	}
	for _, module := range []string{"sqlite3", "goforj-sqlite", "unknown", " goforj.dev/sqlite"} {
		if _, err := sqliteDriverName(module); err == nil {
			t.Fatalf("accepted unsupported driver %q", module)
		}
	}
}

// TestSQLiteDriverClients exercises samples, trace recording and diagnostics with both drivers.
func TestSQLiteDriverClients(t *testing.T) {
	previous := driverName
	t.Cleanup(func() { driverName = previous })
	for _, module := range []string{"github.com/mattn/go-sqlite3", "goforj.dev/sqlite"} {
		t.Run(module, func(t *testing.T) {
			driverName = must(sqliteDriverName(module))
			t.Run("operations", TestModelOperations)
			t.Run("trace", TestClientStatements)
			t.Run("boolean", TestBooleanCount)
		})
	}
}

// TestWorkerVersion checks actual engine versions, module identities and legacy JSON shapes.
func TestWorkerVersion(t *testing.T) {
	binary := must(os.Executable())
	for _, database := range []string{"", "sqlite", "postgres", "mysql", "mariadb"} {
		for _, module := range []string{"", "github.com/mattn/go-sqlite3", "goforj.dev/sqlite"} {
			t.Run(database+"/"+module, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), binary, "version")
				cmd.Env = append(os.Environ(), "MODEL_ENGINE="+database, "MODEL_SQLITE_DRIVER="+module)
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("version: %v\n%s", err, output)
				}
				var got []string
				if err := json.Unmarshal(output, &got); err != nil {
					t.Fatal(err)
				}
				wantLen := 2
				if (database == "" || database == "sqlite") && module != "" {
					wantLen = 3
				}
				if len(got) != wantLen || got[1] != runtime.GOARCH {
					t.Fatalf("unexpected version result %q", got)
				}
				if database == "" || database == "sqlite" {
					pool := must(sql.Open(must(sqliteDriverName(module)), ":memory:"))
					defer pool.Close()
					var version string
					if err := pool.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
						t.Fatal(err)
					}
					if got[0] != version || (module != "" && got[2] != module) {
						t.Fatalf("got %q, want engine %q and module %q", got, version, module)
					}
				}
			})
		}
	}
	cmd := exec.CommandContext(t.Context(), binary, "version")
	cmd.Env = append(os.Environ(), "MODEL_ENGINE=sqlite", "MODEL_SQLITE_DRIVER=unknown")
	if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "unknown MODEL_SQLITE_DRIVER") {
		t.Fatalf("unsupported driver did not fail clearly: %v\n%s", err, output)
	}
}

// TestSQLiteDriverTurns verifies that independently launched workers inherit the selected driver.
func TestSQLiteDriverTurns(t *testing.T) {
	t.Setenv("MODEL_SQLITE_DRIVER", "goforj.dev/sqlite")
	t.Run("mixed", TestRunTurns)
}

// TestWorkerVersionDriverIdentity proves identity comes from the pool rather than the selector.
func TestWorkerVersionDriverIdentity(t *testing.T) {
	previousEngine, previousDriver := engine, driverName
	t.Cleanup(func() { engine, driverName = previousEngine, previousDriver })
	engine = "sqlite"
	t.Setenv("MODEL_SQLITE_DRIVER", "github.com/mattn/go-sqlite3")
	driverName = must(sqliteDriverName("goforj.dev/sqlite"))
	if got := workerVersion(); len(got) != 3 || got[2] != "goforj.dev/sqlite" {
		t.Fatalf("reported selector instead of pool driver: %q", got)
	}
}
