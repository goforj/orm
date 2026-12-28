package models

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestComparisonCases keeps accidental extra clients and duplicate selections out of a run.
func TestComparisonCases(t *testing.T) {
	inputs := "postgres/count/bun,mysql/insert/gorm,mariadb/mixed/laravel,sqlite/delete/ent"
	cases, err := parseComparisons(inputs)
	if err != nil || len(cases) != 4 {
		t.Fatal(cases, err)
	}
	for i, n := range []int{600, 120, 300, 600} {
		if got := cases[i].iterations(); got != n {
			t.Fatal(cases[i], got)
		}
	}
	for _, invalid := range []string{"", inputs + ",", inputs + ",postgres/count/bun", "sqlite/count", "postgres/count/raw", "mysql/update/orm", "bogus/update/gorm", "postgres/missing/ent", "postgres/count/bun/foo"} {
		if _, err := parseComparisons(invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

// TestComparisonFiles checks the deployed candidate snapshot without copying the repository into the worker.
func TestComparisonFiles(t *testing.T) {
	root, dir := t.TempDir(), t.TempDir()
	write := func(file, content string) {
		if err := os.WriteFile(filepath.Join(root, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stageRuntime(filepath.Join(root, "missing"), dir); err == nil {
		t.Fatal("missing source")
	}
	for _, name := range []string{"go.mod", "go.sum", "query.go", "query_test.go", ".env", "README.md"} {
		write(name, "first")
	}
	if _, err := stageRuntime(root, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing destination")
	}
	before, err := stageRuntime(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	for i, name := range []string{"go.mod", "go.sum", "query.go"} {
		if entries[i].Name() != name {
			t.Fatal(entries)
		}
	}
	write("query_test.go", "second")
	if same, err := stageRuntime(root, dir); err != nil || same != before {
		t.Fatal(same, err)
	}
	write("query.go", "second")
	if newHash, err := stageRuntime(root, dir); err != nil || newHash == before {
		t.Fatal(newHash, err)
	}
	if err := os.Symlink(filepath.Join(root, ".env"), filepath.Join(root, "outside.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := stageRuntime(root, dir); err == nil {
		t.Fatal("copied symlink")
	}
}

// comparisonResponse reproduces the unmodified four slot outputs and the test binary's success marker.
func comparisonResponse(round int) string {
	var out strings.Builder
	names := [...]string{"published", "worktree", "raw", "bun"}
	for _, index := range []int{0, 1, 3, 2} {
		fmt.Fprintln(&out, names[(index+round)%4], `{"count":{"ns":20103000,"allocs":7000,"bytes":335000,"engine":"16.16","state":"2000/2001000/0/0/0","sum":600000}}`)
	}
	return out.String() + "PASS"
}

// TestComparisonResults prevents failed processes and incorrect work from entering the summary.
func TestComparisonResults(t *testing.T) {
	c := comparison{"postgres", "count", "bun"}
	for r := range 12 {
		if m, err := c.decodeRound(comparisonResponse(r), r); err != nil || len(m) != 4 {
			t.Fatal(m, err)
		}
	}
	good := comparisonResponse(0)
	for _, replacement := range [][2]string{
		{"PASS", "FAIL"}, {"worktree", "published"}, {"count", "find"}, {`"ns":`, `"ns":10,"ns":`}, {`"sum":600000`, `"sum":null`},
		{"600000", "599999"}, {"2001000", "2000999"}, {"20103000", "0"}, {"20103000", "`bad`"}, {"7000", `"bad"`}, {"16.16", "17.0"}, {`"state":`, `"extra":1,"state":`},
	} {
		if _, err := c.decodeRound(strings.Replace(good, replacement[0], replacement[1], 1), 0); err == nil {
			t.Fatal(replacement)
		}
	}
}

// TestComparisonLifecycle exercises the full host protocol without starting Docker.
func TestComparisonLifecycle(t *testing.T) {
	for _, failure := range []string{"", "runtime", "runner", "build", "pin", "trace", "round", "cancel", "version", "invalid"} {
		t.Run("host-"+failure, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var stopped []string
			var stages, rounds int
			rejected := errors.New("unavailable")
			cmd := func(_ context.Context, args ...string) (string, error) {
				switch args[0] {
				case "run":
					if args[4] == "none" {
						return "worker", nil
					}
					return "postgres", nil
				case "stop":
					stopped = append(stopped, args[len(args)-1])
					return "", nil
				case "cp":
					stages++
					if stages == 1 && failure == "runtime" || stages == 2 && failure == "runner" {
						return "", rejected
					}
				case "exec":
					switch {
					case args[1] == "postgres":
						return "on\non", nil
					case slices.Contains(args, "GOMAXPROCS=4"):
						if failure == "build" {
							return "", rejected
						}
						if failure == "pin" {
							return "", nil
						}
						return "v0.11.0", nil
					case slices.Contains(args, "trace"):
						if failure == "trace" {
							return "", rejected
						}
						return `{"count":["SELECT COUNT(*) FROM posts WHERE published=$1"]}`, nil
					default:
						r := rounds
						rounds++
						response := comparisonResponse(r)
						if r == 1 {
							switch failure {
							case "round":
								return "", rejected
							case "cancel":
								cancel()
							case "version":
								return strings.ReplaceAll(response, "16.16", "16.15"), nil
							case "invalid":
								return "PASS", nil
							}
						}
						return response, nil
					}
				}
				return "", nil
			}
			err := runComparisons(t, ctx, cmd, "image", "candidate", "test", []comparison{{"postgres", "count", "bun"}})
			if (err != nil) != (failure != "") {
				t.Fatal(err)
			}
			expected := []string{"postgres", "worker"}
			if slices.Contains([]string{"runtime", "runner", "build", "pin"}, failure) {
				expected = expected[1:]
			}
			if !slices.Equal(stopped, expected) {
				t.Fatal(stopped)
			}
			if failure == "" && rounds != 12 || failure == "cancel" && (!errors.Is(err, context.Canceled) || rounds != 2) {
				t.Fatal(rounds, err)
			}
		})
	}
}
