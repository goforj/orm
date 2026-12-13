// Package examples_test verifies the standalone programs from the same entry points as readers.
package examples_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPrograms runs every example command and compares its output with its fixture.
func TestPrograms(t *testing.T) {
	programs, err := filepath.Glob("*/main.go")
	if err != nil || len(programs) == 0 {
		t.Fatal("discover example programs", err)
	}
	for _, src := range programs {
		dir := filepath.Dir(src)
		t.Run(dir, func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join(dir, "testdata", "output.txt"))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "go", "run", "-race", "./"+dir)
			got, err := cmd.Output()
			if err != nil {
				if e, ok := err.(*exec.ExitError); ok {
					t.Log(string(e.Stderr))
				}
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("output %q, want %q", strings.TrimSpace(string(got)), strings.TrimSpace(string(want)))
			}
		})
	}
}
