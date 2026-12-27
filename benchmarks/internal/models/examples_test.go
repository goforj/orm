package models

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestExamples checks every executable client and operation without a database.
func TestExamples(t *testing.T) {
	got, err := examples(filepath.Join("..", "..", "models"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(clients) {
		t.Fatalf("got %d clients, want %d", len(got), len(clients))
	}
	for _, client := range clients {
		if len(got[client]) != len(operations) {
			t.Fatalf("%s: got %d operations, want %d", client, len(got[client]), len(operations))
		}
		for _, op := range operations {
			code := got[client][op]
			if !strings.Contains(code, "return ") || strings.HasPrefix(code, "case ") {
				t.Errorf("%s/%s: invalid displayed implementation %q", client, op, code)
			}
		}
	}
	if !strings.Contains(got["orm"]["nested"], "WithPosts") || !strings.Contains(got["ent"]["related"], "WithComments") {
		t.Fatal("missing nested or related eager loading")
	}
}

// TestImplementation checks branch boundaries, shared cases, setup and mixed composition.
func TestImplementation(t *testing.T) {
	source := "func native() run {\n\treturn func() {\n\t\tif op == \"nested\" {\n\t\t\treturn nested\n\t\t}\n\t\tq := query()\n\t\tp := fields()\n\t\tswitch op {\n\t\tcase \"find\":\n\t\t\treturn q.Find()\n\t\tcase \"list\", \"related\":\n\t\t\treturn q.Where(p.ID)\n\t\tcase \"update\":\n\t\t\treturn q.Update(p.ID)\n\t\t}\n\t}\n}\nfunc mixed(fn run) run {\n\treturn fn\n}\n"
	read := func(string) (string, error) { return source, nil }
	for _, test := range []struct {
		op, want string
	}{
		{"find", "q := query()\nreturn q.Find()"},
		{"list", "q := query()\np := fields()\nreturn q.Where(p.ID)"},
		{"related", "q := query()\np := fields()\nreturn q.Where(p.ID)"},
		{"nested", "return nested"},
		{"mixed", "return fn\n\n// find\nq := query()\nreturn q.Find()\n\n// update\nq := query()\np := fields()\nreturn q.Update(p.ID)"},
	} {
		t.Run(test.op, func(t *testing.T) {
			got, err := implementation(read, "orm", test.op)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

// TestImplementationFailures makes malformed source an actionable error instead of a panic.
func TestImplementationFailures(t *testing.T) {
	for _, test := range []struct {
		name, client, op, source, want string
	}{
		{"unknown client", "unknown", "find", "", "unknown client"},
		{"missing function", "raw", "find", "", "missing function raw"},
		{"unterminated function", "raw", "find", "func raw() {", "unterminated function raw"},
		{"missing case", "raw", "find", "func raw() {\n}", "missing workload raw/find"},
		{"unterminated case", "raw", "find", "func raw() {\n\t\tcase \"find\":\n\t\t\treturn 1\n}", "unterminated workload raw/find"},
		{"missing nested", "orm", "nested", "func native() {\n}", "missing workload orm/nested"},
		{"unterminated nested", "orm", "nested", "func native() {\n\t\tif op == \"nested\" {\n}", "unterminated workload orm/nested"},
		{"missing mixed", "raw", "mixed", "", "missing function mixed"},
		{"malformed mixed", "raw", "mixed", "func mixed() {\n}", "missing mixed function body"},
		{"missing mixed find", "raw", "mixed", "func mixed(fn run) run {\n\treturn fn\n}\n", "missing function raw"},
		{"missing mixed update", "raw", "mixed", "func mixed(fn run) run {\n\treturn fn\n}\nfunc raw() {\n\t\tcase \"find\":\n\t\t\treturn 1\n\t\t}\n}", "missing workload raw/update"},
	} {
		t.Run(test.name, func(t *testing.T) {
			read := func(string) (string, error) { return test.source, nil }
			if _, err := implementation(read, test.client, test.op); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got error %v, want %q", err, test.want)
			}
		})
	}
	sentinel := errors.New("read failed")
	read := func(string) (string, error) { return "", sentinel }
	for _, op := range []string{"find", "mixed"} {
		if _, err := implementation(read, "raw", op); !errors.Is(err, sentinel) {
			t.Errorf("%s: lost read failure: %v", op, err)
		}
	}
}

// TestExamplesFailures checks filesystem failures and includes the affected workload.
func TestExamplesFailures(t *testing.T) {
	dir := t.TempDir()
	if got, err := examples(dir); got != nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "raw/find") {
		t.Fatalf("got %v, %v, want contextual missing-file error", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := examples(dir); got != nil || err == nil || !strings.Contains(err.Error(), "raw/find: missing function raw") {
		t.Fatalf("got %v, %v, want contextual missing-function error", got, err)
	}
}

// TestDedent protects internal whitespace used by displayed source examples.
func TestDedent(t *testing.T) {
	for _, test := range []struct{ code, want string }{
		{"", ""},
		{"\n\t\tfirst\n\t\t\tnested\n\n\t\tlast\n\t", "first\n\tnested\n\nlast"},
		{"  first\n    nested\n ", "first\n  nested"},
	} {
		if got := dedent(test.code); got != test.want {
			t.Errorf("dedent(%q) = %q, want %q", test.code, got, test.want)
		}
	}
}
