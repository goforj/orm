package main

import (
	"bytes"
	"flag"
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
		if err := run(tc.args, &out); err != tc.err || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "ORM_DATABASE") {
			t.Errorf("%v: %v, %s", tc.args, err, out.String())
		}
	}
	for _, args := range [][]string{nil, {"syn"}, {"-dir", t.TempDir() + "/missing"}, {"-typo"}} {
		var out bytes.Buffer
		if err := run(args, &out); err == nil || err == flag.ErrHelp {
			t.Errorf("expected a usage error for %v, got %v", args, err)
		}
	}
}
