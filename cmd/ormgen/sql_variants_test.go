package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSharedReport runs the same generated package with two different drivers.
func TestSharedReport(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	for _, driver := range []string{"mysql", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dsn := os.Getenv("ORM_" + strings.ToUpper(driver) + "_DSN")
			if dsn == "" {
				t.Skip("requires a server database")
			}
			root := filepath.Join(t.TempDir(), "reports")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "reports.db")
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ORM_DATABASE_SQLITE", path)
			t.Setenv("ORM_DATABASE_"+strings.ToUpper(driver), dsn)
			table := fmt.Sprintf("orm_deliveries_%d", time.Now().UnixNano())
			for _, engine := range []string{"sqlite", driver} {
				pool, err := openSchema(engine, "ORM_DATABASE_"+strings.ToUpper(engine))
				if err != nil {
					t.Fatal(err)
				}
				defer pool.Close()
				typ := "BIGINT"
				if engine == "mysql" {
					typ = "BIGINT UNSIGNED"
				}
				if _, err := pool.Exec("CREATE TABLE " + table + " (event_id " + typ + " NOT NULL, delivered DATE NOT NULL)"); err != nil {
					t.Fatal(err)
				}
				defer pool.Exec("DROP TABLE " + table)
				if _, err := pool.Exec("INSERT INTO " + table + " VALUES (7,'2026-01-01'),(7,'2026-01-01'),(7,'2026-01-02'),(8,'2026-01-01')"); err != nil {
					t.Fatal(err)
				}
			}
			query := fmt.Sprintf(`-- orm:queries
-- name: DeliveryCounts :many
SELECT event_id, COUNT(*) AS total
FROM %s
WHERE event_id = sqlc.arg(event_id) AND delivered = sqlc.arg(day)
GROUP BY event_id;`, table)
			if err := os.WriteFile(filepath.Join(root, "board.sql"), []byte(query), 0600); err != nil {
				t.Fatal(err)
			}
			flags := []string{"-native", "-dir", root, "-driver", driver + ",sqlite"}
			if err := schemaCommand("sync", flags); err != nil {
				t.Fatal(err)
			}
			if err := schemaCommand("sync", append(flags, "-check")); err != nil {
				t.Fatal(err)
			}
			test, err := os.ReadFile("testdata/shared_report_test.go")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "shared_test.go"), test, 0600); err != nil {
				t.Fatal(err)
			}
			runGeneratedApp(t, root, driver)

			generated := filepath.Join(root, "queries_gen.go")
			before, err := os.ReadFile(generated)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := openSchema("sqlite", "ORM_DATABASE_SQLITE")
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			if _, err := pool.Exec("DROP TABLE " + table); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec("CREATE TABLE " + table + " (event_id TEXT NOT NULL, delivered DATE NOT NULL)"); err != nil {
				t.Fatal(err)
			}
			if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "event_id has incompatible types") {
				t.Fatalf("expected an event_id type mismatch, got %v", err)
			}
			if after, err := os.ReadFile(generated); err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed sync changed bindings", err)
			}
		})
	}
}

// TestVariantTypes rejects changes that would silently move data between fields.
func TestVariantTypes(t *testing.T) {
	column := func(name, typ string) sqlColumn {
		c := sqlColumn{Name: name}
		c.Type.Name = typ
		return c
	}
	signed := column("id", "integer")
	unsigned := column("id", "bigint unsigned")
	for _, pair := range [][2]sqlColumn{{signed, unsigned}, {unsigned, signed}} {
		if err := pair[0].mergeType(pair[1], false); err != nil {
			t.Fatal(err)
		}
		if got, err := pair[0].scalar(); err != nil || got != "*int64" {
			t.Fatal(got, err)
		}
	}
	required := signed
	required.NotNull = true
	for _, other := range []sqlColumn{required, column("other", "integer"), column("id", "text"), column("id", "unknown")} {
		if err := signed.mergeType(other, false); err == nil {
			t.Fatal("accepted", other)
		}
	}
	date := column("cutoff", "datetime")
	if err := date.mergeType(column("cutoff", "timestamp"), true); err != nil {
		t.Fatal(err)
	}
	if err := date.mergeType(date, false); err == nil {
		t.Fatal("accepted unknown result type")
	}
	day := column("cutoff", "DATE")
	if err := day.mergeType(column("cutoff", "pg_catalog.date"), true); err != nil {
		t.Fatal(err)
	}
	if err := day.mergeType(date, true); err == nil {
		t.Fatal("accepted incompatible date and timestamp inputs")
	}
	if err := day.mergeType(day, false); err == nil {
		t.Fatal("accepted an untyped DATE projection")
	}
	stmt := sqlStatement{Name: "ByID", Params: []sqlParam{{Number: 1, Column: signed}}, Columns: []sqlColumn{signed}}
	for _, v := range []sqlStatement{
		{},
		{Name: "ByID", Params: []sqlParam{{Number: 2, Column: signed}}, Columns: stmt.Columns},
		{Name: "ByID", Params: []sqlParam{{Number: 1, Column: required}}, Columns: stmt.Columns},
		{Name: "ByID", Params: stmt.Params, Columns: []sqlColumn{required}},
	} {
		if err := stmt.addVariant("sqlite", v); err == nil {
			t.Fatal("accepted", v)
		}
	}
}

// TestReportDrivers checks the CLI before any generated files change.
func TestReportDrivers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORM_DATABASE_SQLITE", path)
	t.Setenv("ORM_DATABASE_MYSQL", "")
	for _, tc := range []struct{ flags, want string }{
		{"-driver sqlite,mysql", "sync -native"},
		{"-native -driver sqlite,sqlite", "duplicate driver"},
		{"-native -driver sqlite,mysql", "ORM_DATABASE_MYSQL"},
	} {
		if err := schemaCommand("sync", append([]string{"-dir", dir}, strings.Fields(tc.flags)...)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.flags, err)
		}
	}
	if _, err := planPackage(&catalog{variants: []*catalog{{}}}, dir, &packageSource{}, nil, false, syncOutput{}); err == nil {
		t.Fatal("accepted model package")
	}
}
