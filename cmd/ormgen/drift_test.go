package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// TestSyncCheck exercises model moves and manual edits through the same command used in CI.
func TestSyncCheck(t *testing.T) {
	root := t.TempDir()
	dbFile := filepath.Join(root, "test.db")
	t.Setenv("ORM_DATABASE", dbFile)
	db, err := gorm.Open(sqlite.Open(dbFile))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "old")
	if err := schemaCommand("make:model", []string{"-dir", old, "-table", "items"}); err != nil {
		t.Fatal(err)
	}
	args := []string{"-model-queries", "-dir", root}
	check := func(want ...string) {
		t.Helper()
		err := schemaCommand("sync", append([]string{"-check"}, args...))
		if len(want) == 0 {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		if err == nil || err.Error() != "ormgen: run sync to update:\n"+strings.Join(want, "\n") {
			t.Fatal(want, err)
		}
	}
	sync := func() {
		t.Helper()
		if err := schemaCommand("sync", args); err != nil {
			t.Fatal(err)
		}
	}
	check("old/queries_gen.go")
	prev := filepath.Join(old, "queries_gen.go")
	if _, err := os.Stat(prev); !os.IsNotExist(err) {
		t.Fatal("check created bindings", err)
	}
	sync()
	check()
	original, err := os.ReadFile(prev)
	if err != nil {
		t.Fatal(err)
	}
	stale := append(append([]byte(nil), original...), []byte("\n// stale generated output\n")...)
	if err := os.WriteFile(prev, stale, 0644); err != nil {
		t.Fatal(err)
	}
	check("old/queries_gen.go")
	currentBinding, err := os.ReadFile(prev)
	if err != nil || string(currentBinding) != string(stale) {
		t.Fatal("check rewrote existing bindings", err)
	}
	sync()
	check()
	model := filepath.Join(old, "item.go")
	source, err := os.ReadFile(model)
	if err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(root, "new")
	if err := os.Mkdir(next, 0755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(next, "catalog.go")
	if err := os.Rename(model, moved); err != nil {
		t.Fatal(err)
	}
	check("new/queries_gen.go", "old/queries_gen.go")
	if _, err := os.Stat(prev); err != nil {
		t.Fatal("check removed old bindings", err)
	}
	sync()
	check()
	if _, err := os.Stat(prev); !os.IsNotExist(err) {
		t.Fatal("sync retained old bindings", err)
	}
	current, err := os.ReadFile(moved)
	if err != nil || string(current) != string(source) {
		t.Fatal("model changed on move", err)
	}
}
