package main

import (
	"bytes"
	"flag"
	"io"
	"strings"
	"testing"
)

// TestCommandHelp ensures the first command works before configuring a database.
func TestCommandHelp(t *testing.T) {
	t.Setenv("ORM_DATABASE", "")
	for _, tc := range []struct {
		args []string
		want string
		err  error
	}{
		{[]string{"-h"}, "ormgen sync -dir internal/uptime -diff", flag.ErrHelp},
		{[]string{"help"}, "ormgen make:model", nil},
		{[]string{"help", "sync"}, "ormgen sync [options]", flag.ErrHelp},
		{[]string{"sync", "-h"}, "-check", flag.ErrHelp},
		{[]string{"make:model", "--help"}, "-append-only", flag.ErrHelp},
	} {
		var out bytes.Buffer
		if err := run(tc.args, io.Discard, &out); err != tc.err || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "ORM_DATABASE") {
			t.Errorf("%v: %v, %s", tc.args, err, out.String())
		}
	}
	for _, args := range [][]string{nil, {"syn"}, {"-dir", t.TempDir() + "/missing"}, {"-typo"}, {"version", "sync"}, {"--version", "extra"}} {
		var out bytes.Buffer
		if err := run(args, io.Discard, &out); err == nil || err == flag.ErrHelp {
			t.Errorf("expected a usage error for %v, got %v", args, err)
		}
	}
}

// TestGeneratorVersion keeps the installed module version available without a schema or sqlc.
func TestGeneratorVersion(t *testing.T) {
	t.Setenv("ORM_DATABASE", "")
	t.Setenv("PATH", "")
	for _, arg := range []string{"version", "-version", "--version"} {
		var out, diagnostics bytes.Buffer
		err := run([]string{arg}, &out, &diagnostics)
		if err != nil || diagnostics.Len() != 0 || !strings.HasPrefix(out.String(), "ormgen ") || len(strings.Fields(out.String())) != 2 {
			t.Errorf("%s: output %q, diagnostics %q, error %v", arg, out.String(), diagnostics.String(), err)
		}
	}
}
