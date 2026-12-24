package main

import (
	"bytes"
	"database/sql"
	"goforj.dev/sqlite"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNamedSQLSync checks that sqlc diagnostics and stale methods participate in sync.
func TestNamedSQLSync(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	dir := t.TempDir()
	db := filepath.Join(dir, "app.db")
	t.Setenv("ORM_DATABASE", db)
	schema, err := os.ReadFile("../../integration/catalog/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := sql.Open(sqlite.DriverName, db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"account.sql", "account.go"} {
		data, err := os.ReadFile("../../integration/examples/modelsql/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	flags := []string{"-native", "-dir", dir}
	if err := schemaCommand("sync", flags); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "queries_gen.go"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	generated := read()
	want, err := os.ReadFile("../../integration/examples/modelsql/queries_gen.go")
	if err != nil || !bytes.Equal(generated, want) {
		t.Fatal("regenerate the SQL example", err)
	}
	if err := schemaCommand("sync", append(flags, "-check")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "account.sql")
	for stmt, detail := range map[string]string{
		"-- name: Summary :one\nSELECT missing FROM accounts;": "account.sql:2",
		"-- name: ByID :one\nSELECT * FROM accounts;":          "method already exists",
		"-- name: Remove :exec\nDELETE FROM accounts;":         "expected SELECT",
	} {
		if err := os.WriteFile(path, []byte(stmt), 0600); err != nil {
			t.Fatal(err)
		}
		if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), detail) {
			t.Fatalf("%q: %v", stmt, err)
		}
		if !bytes.Equal(read(), generated) {
			t.Fatal("failed sync overwrote bindings")
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := schemaCommand("sync", append(flags, "-check")); err == nil {
		t.Fatal("stale methods not reported")
	}
	if err := schemaCommand("sync", flags); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(read(), []byte("AccountSummary")) {
		t.Fatal("stale method survived sync")
	}
}
