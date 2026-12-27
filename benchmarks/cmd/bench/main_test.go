package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRun checks dispatch without starting a benchmark or creating reports.
func TestRun(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "usage:"},
		{[]string{"other"}, "usage:"},
		{[]string{"isolated", "--current", "HEAD"}, "--base"},
		{[]string{"models", "--invalid"}, "usage:"},
		{[]string{"supplement"}, "output directory"},
	} {
		t.Chdir(filepath.Join(root, "benchmarks"))
		if err := run(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v", tc.args, err)
		}
		if cwd, err := os.Getwd(); err != nil || cwd != root {
			t.Fatal(cwd, err)
		}
	}
	t.Chdir(t.TempDir())
	if err := run(nil); err == nil {
		t.Fatal("accepted an unrelated directory")
	}
}
