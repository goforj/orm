package models

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestInputProvenance protects both committed and untracked client sources.
func TestInputProvenance(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(root, "benchmarks", name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	write("models/ent/post.go", "generated")
	write("models/postgres.sql", "fixture")
	write("cmd/bench/main.go", "cli")
	write("internal/models/verify.go", "checks")
	git("add", "benchmarks")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "test: fixture")
	if _, err := revision(root); err != nil {
		t.Fatal(err)
	}
	hash, err := fingerprint(root)
	if err != nil {
		t.Fatal(err)
	}
	write("models/results.json", "snapshot")
	write("models/extended/main.go", "separate module")
	if got, err := fingerprint(root); err != nil || got != hash {
		t.Fatal(got, err)
	}
	if _, err := revision(root); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"models/ent/new.go", "models/ent/post.go", "models/postgres.sql", "cmd/bench/main.go", "internal/models/verify.go"} {
		write(file, "changed")
		got, err := fingerprint(root)
		if err != nil || got == hash {
			t.Fatalf("%s: %s %v", file, got, err)
		}
		if _, err := revision(root); err == nil {
			t.Fatalf("uncommitted %s accepted", file)
		}
		hash = got
	}
}
