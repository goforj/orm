package main

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite"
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
		"-- name: Mixed :many\nSELECT id FROM accounts WHERE id = sqlc.arg(id) LIMIT ?;": "use sequential placeholders",
		"-- name: Summary :one\nSELECT missing FROM accounts;":                           "account.sql:2",
		"-- name: ByID :one\nSELECT * FROM accounts;":                                    "method already exists",
		"-- name: Remove :exec\nSELECT id FROM accounts;":                                "expected INSERT",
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

// TestSQLGroupSync checks a directory that starts with SQL alone and never owns a table.
func TestSQLGroupSync(t *testing.T) {
	if _, err := exec.LookPath("sqlc"); err != nil {
		t.Skip("requires sqlc v1.31.1")
	}
	root := t.TempDir()
	db := filepath.Join(root, "app.db")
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
	// SQLite preserves column widths in sqlc metadata for joined projections.
	sized := strings.Replace(string(schema), "label TEXT NOT NULL", "label VARCHAR(80) NOT NULL", 1)
	if sized == string(schema) {
		t.Fatal("missing label column in the SQL fixture")
	}
	if _, err := pool.Exec(sized); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "analytics")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	flags := []string{"-native", "-dir", root}
	sync := func() {
		t.Helper()
		if err := schemaCommand("sync", flags); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(dir, "queries_gen.go")
	write("other.sql", []byte("-- name: Ignore :one\nSELECT missing FROM accounts;"))
	sync()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("unmarked file was processed", err)
	}
	src, err := os.ReadFile("../../integration/examples/analytics/dashboard.sql")
	if err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", src)
	sync()
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("../../integration/examples/analytics/queries_gen.go")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("regenerate analytics queries", err)
	}
	if err := schemaCommand("sync", append(flags, "-check")); err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", []byte("-- orm:queries\n-- name: Query :many\nSELECT id FROM accounts;"))
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "DashboardQuery") {
		t.Fatal("expected a query type collision", err)
	}
	if after, err := os.ReadFile(target); err != nil || !bytes.Equal(after, got) {
		t.Fatal("name collision changed bindings", err)
	}
	write("dashboard.sql", src)
	write("doc.go", []byte("package reporting\n"))
	sync()
	if got, err := os.ReadFile(target); err != nil || !bytes.Contains(got, []byte("package reporting\n")) {
		t.Fatal("wrong package", err)
	}
	write("dashboard_.sql", src)
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "both generate") {
		t.Fatal("expected duplicate query group", err)
	}
	if err := os.Remove(filepath.Join(dir, "dashboard_.sql")); err != nil {
		t.Fatal(err)
	}
	write("dashboard.sql", src)
	if err := os.Remove(filepath.Join(dir, "dashboard.sql")); err != nil {
		t.Fatal(err)
	}
	sync()
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("stale group survived", err)
	}
	write("dashboard.sql", src)
	write("queries_gen.go", []byte("package reporting\n"))
	if err := schemaCommand("sync", flags); err == nil || !strings.Contains(err.Error(), "does not own") {
		t.Fatal("expected ownership guard", err)
	}
}

// TestSQLTimeInput keeps nullable cutoffs typed without changing the scan type of aggregates.
func TestSQLTimeInput(t *testing.T) {
	var col sqlColumn
	col.Name = "cutoff"
	col.Type.Name = "DATETIME"
	stmt := sqlStatement{Name: "Remove", Text: "DELETE FROM reviews WHERE created_at < ?", Cmd: ":exec"}
	stmt.Params = []sqlParam{{Number: 1, Column: col}}
	var methods sqlMethods
	if err := stmt.render(&methods, model{Name: "Reviews"}, "reviews.sql", "sqlite", nil); err != nil {
		t.Fatal(err)
	}
	if !methods.needsTime || !strings.Contains(methods.String(), "cutoff *time.Time") {
		t.Fatal(methods.String())
	}
	if _, err := col.scalar(); err == nil {
		t.Fatal("timestamp result requires an explicit cast")
	}
	col.Array = true
	if col.timeInput() {
		t.Fatal("array treated as a scalar timestamp")
	}
}

// TestSQLScalarSize keeps sized columns equivalent to their unsized counterparts.
func TestSQLScalarSize(t *testing.T) {
	for name, want := range map[string]string{
		"VARCHAR(80)": "*string", "CHAR ( 8 )": "*string", "decimal(12, 2)": "*string",
		"pg_catalog.numeric(8,3)": "*string", "VARBINARY(16)": "*[]byte",
		"varchar(bad)": "", "int(8) custom": "", "unknown(8)": "", "timestamp(3)": "",
	} {
		var c sqlColumn
		c.Type.Name = name
		got, err := c.scalar()
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%s: got %q, %v, want %q", name, got, err, want)
		}
	}
	var cutoff sqlColumn
	cutoff.Type.Name = "timestamp(3)"
	if !cutoff.timeInput() {
		t.Fatal("sized timestamp lost its input type")
	}
}
