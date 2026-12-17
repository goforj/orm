package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goforj.dev/sqlite"
)

// TestDeletionAliases checks generation across files and preserves working bindings on unsafe edits.
func TestDeletionAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rows.sqlite")
	t.Setenv("ORM_DATABASE", path)
	db, err := sql.Open(sqlite.DriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, removed_at DATETIME)"); err != nil {
		t.Fatal(err)
	}
	write := func(name, code string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
	}
	sync := func() error { return schemaCommand("sync", []string{"-native", "-dir", dir}) }
	const model = `package items
//orm:columns
type Item struct {
	ID int64
	RemovedAt Marker
}
func (Item) TableName() string { return "items" }
`
	const aliases = `package items
import "goforj.dev/orm"
type Marker = (Timestamp)
type Timestamp = orm.DeletedAt
type Pointer = *Marker
`
	write("item.go", model)
	write("marker.go", aliases)
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	bindings := filepath.Join(dir, "queries_gen.go")
	generated, err := os.ReadFile(bindings)
	if err != nil || !bytes.Contains(generated, []byte(`Deleted: "removed_at"`)) {
		t.Errorf("missing soft deletion scope on a local alias: %v", err)
	}
	for _, tc := range []struct{ field, want string }{
		{"*Marker `db:\"removed_at\"`", "extra pointer"},
		{"Pointer", "extra pointer"},
		{"Marker `db:\"-\"`", "cannot ignore"},
		{"Marker //orm:column -", "cannot ignore"},
	} {
		write("item.go", strings.Replace(model, "RemovedAt Marker", "RemovedAt "+tc.field, 1))
		if err := sync(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q for %s, got %v", tc.want, tc.field, err)
		}
		if got, err := os.ReadFile(bindings); err != nil || !bytes.Equal(generated, got) {
			t.Errorf("failed sync replaced working bindings for %s", tc.field)
		}
	}
	// Aliases can hide GORM's scanner even when no import appears in the model file.
	write("marker.go", `package items
import "gorm.io/gorm"
type Marker = (Timestamp)
type Timestamp = gorm.DeletedAt
type Pointer = *Marker
type Wrapped[T any] = Marker
type Pair[A, B any] = Marker
type Value[Marker any] = Marker
`)
	for _, field := range []string{
		"Marker", "Pointer", "Wrapped[int]", "Pair[int, int]", "Value[Marker]",
		"Value[Value[Value[Value[Value[Marker]]]]]",
		"DeletedAt", "(legacy.DeletedAt)", "*legacy.DeletedAt", "Marker `db:\"-\"`",
	} {
		src := strings.Replace(model, "RemovedAt Marker", "RemovedAt "+field, 1)
		if field == "DeletedAt" {
			src = strings.Replace(src, "package items", "package items\nimport . \"gorm.io/gorm\"", 1)
		}
		if strings.Contains(field, "legacy.") {
			src = strings.Replace(src, "package items", "package items\nimport legacy \"gorm.io/gorm\"", 1)
			src = strings.Replace(src, field, field+" `db:\"removed_at\"`", 1)
		}
		write("item.go", src)
		for _, mode := range [][]string{nil, {"-check"}, {"-diff"}} {
			err := schemaCommand("sync", append([]string{"-native", "-dir", dir}, mode...))
			if err == nil || !strings.Contains(err.Error(), "orm.DeletedAt") {
				t.Errorf("expected migration guidance for %s %v, got %v", field, mode, err)
			}
			if got, err := os.ReadFile(bindings); err != nil || !bytes.Equal(generated, got) {
				t.Fatalf("rejected sync replaced working bindings for %s", field)
			}
		}
	}
	// The local type parameter shadows the package alias for GORM's marker.
	write("item.go", strings.Replace(model, "RemovedAt Marker", "RemovedAt Value[string] `db:\"removed_at\"`", 1))
	if err := sync(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(bindings); err != nil || bytes.Contains(got, []byte("Deleted:")) {
		t.Fatalf("generic string field acquired a deletion scope: %v", err)
	}
}
