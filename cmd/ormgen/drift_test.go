package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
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
	preview := func(check bool, fragments ...string) {
		t.Helper()
		flags := []string{"-diff"}
		if check {
			flags = append(flags, "-check")
		}
		var out bytes.Buffer
		err := schemaCommandTo("sync", append(flags, args...), &out)
		if check && len(fragments) > 0 {
			if err == nil || !strings.Contains(err.Error(), "ormgen: run sync to update:") {
				t.Fatal(err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		if len(fragments) == 0 && out.Len() != 0 {
			t.Fatal(out.String())
		}
		for _, part := range fragments {
			if !strings.Contains(out.String(), part) {
				t.Fatalf("missing %q in %.500s", part, out.String())
			}
		}
		if out.Len() > 0 {
			cmd := exec.Command("git", "apply", "--check", "-")
			cmd.Dir = root
			cmd.Stdin = &out
			if msg, err := cmd.CombinedOutput(); err != nil {
				t.Fatal(err, string(msg))
			}
		}
	}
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
	preview(false, "--- /dev/null", "+++ b/old/queries_gen.go")
	t.Run("missing git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if err := schemaCommandTo("sync", append([]string{"-diff"}, args...), io.Discard); !errors.Is(err, exec.ErrNotFound) {
			t.Fatal(err)
		}
	})
	prev := filepath.Join(old, "queries_gen.go")
	if _, err := os.Stat(prev); !os.IsNotExist(err) {
		t.Fatal("check created bindings", err)
	}
	sync()
	check()
	t.Run("clean without git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if err := schemaCommandTo("sync", append([]string{"-diff", "-check"}, args...), io.Discard); err != nil {
			t.Fatal(err)
		}
	})
	preview(true)
	original, err := os.ReadFile(prev)
	if err != nil {
		t.Fatal(err)
	}
	stale := append(append([]byte(nil), original...), []byte("\n// stale generated output\n")...)
	if err := os.WriteFile(prev, stale, 0644); err != nil {
		t.Fatal(err)
	}
	check("old/queries_gen.go")
	preview(true, "--- a/old/queries_gen.go", "-// stale generated output")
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
	preview(false, "+++ b/new/queries_gen.go", "--- a/old/queries_gen.go", "+++ /dev/null")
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

// TestDiffErrors ensures a failed preview cannot escape its scratch directory or report success.
func TestDiffErrors(t *testing.T) {
	root := t.TempDir()
	c := change{path: filepath.Join(root, "..", "outside.go"), after: []byte("package example")}
	if err := writeDiff(root, []change{c}, io.Discard); err == nil || !strings.Contains(err.Error(), "invalid diff path") {
		t.Fatal(err)
	}
	c.path = filepath.Join(root, "example.go")
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	if err := writeDiff(root, []change{c}, writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	c.exists = true
	c.before = c.after
	if err := writeDiff(root, []change{c}, io.Discard); err == nil || !strings.Contains(err.Error(), "no diff") {
		t.Fatal(err)
	}
}
