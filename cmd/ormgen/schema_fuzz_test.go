package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// FuzzSchemaRoundTrip varies key layouts and nullable scalar types while preserving handwritten source.
func FuzzSchemaRoundTrip(f *testing.F) {
	f.Add(byte(0), []byte{0, 1, 2, 3})
	f.Add(byte(1), []byte{4, 5, 6, 7})
	f.Add(byte(2), []byte{2, 4, 0, 8, 9, 10, 11})
	f.Fuzz(func(t *testing.T, shape byte, fields []byte) {
		if len(fields) > 8 {
			t.Skip()
		}
		db, err := gorm.Open(sqlite.Open(":memory:"))
		if err != nil {
			t.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		pool.SetMaxOpenConns(1)
		columns := []string{"id INTEGER PRIMARY KEY"}
		switch shape % 3 {
		case 1:
			columns = []string{"slug TEXT PRIMARY KEY NOT NULL"}
		case 2:
			columns = []string{"tenant INTEGER NOT NULL", "slug TEXT NOT NULL", "id INTEGER"}
		}
		types := []struct{ sql, goType string }{{"TEXT", "string"}, {"INTEGER", "int64"}, {"BOOLEAN", "bool"}, {"DATETIME", "time.Time"}, {"BLOB", "[]byte"}, {"REAL", "float64"}}
		var expected []string
		for i, b := range fields {
			mapping := types[int(b/2)%len(types)]
			typ := mapping.sql
			if b%2 == 1 {
				typ += " NOT NULL"
			} else if mapping.sql != "BLOB" {
				mapping.goType = "*" + mapping.goType
			}
			expected = append(expected, fmt.Sprintf("Field%d %s ", i, mapping.goType))
			columns = append(columns, fmt.Sprintf("field_%d %s", i, typ))
		}
		if shape%3 == 2 {
			columns = append(columns, "PRIMARY KEY(slug,tenant)")
		}
		if err := db.Exec("CREATE TABLE entries (" + strings.Join(columns, ", ") + ")").Error; err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), "records")
		if err := scaffold(testCatalogDB(db), dir, "entries", "Entry"); err != nil {
			t.Fatal(err)
		}
		read := func(name string) []byte {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		source := read("entry.go")
		expected = append(expected, []string{"ID int64 ", "ID string ", "ID *int64 "}[shape%3])
		compact := strings.Join(strings.Fields(string(source)), " ")
		for _, field := range expected {
			if !strings.Contains(compact, field) {
				t.Fatalf("expected %q in %s", field, source)
			}
		}
		source = append(source, []byte("\n// Label identifies this model.\nfunc (Entry) Label() string { return \"entry\" }\n")...)
		if err := os.WriteFile(filepath.Join(dir, "entry.go"), source, 0644); err != nil {
			t.Fatal(err)
		}
		if err := syncMappings(db, dir, true); err != nil {
			t.Fatal(err)
		}
		bindings := read("queries_gen.go")
		if err := runSync(testCatalogDB(db), dir, true, syncOutput{check: true}); err != nil {
			t.Fatal(err)
		}
		if err := syncMappings(db, dir, true); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(bindings, read("queries_gen.go")) || !bytes.Equal(source, read("entry.go")) {
			t.Fatal("sync changed model or bindings")
		}
	})
}
