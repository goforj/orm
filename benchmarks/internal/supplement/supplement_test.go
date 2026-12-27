package supplement

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fixture creates a complete paired release comparison without external services.
func fixture(t *testing.T) (runner, string, string, []string) {
	t.Helper()
	root := t.TempDir()
	meta := fmt.Sprintf("Base %s\nCurrent %s\nHarness %s\ngo version go1.27.5 linux/arm64\n6 samples, 200ms\n", strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40))
	rows := []string{"version,sample,workload,ns/op,B/op,allocs/op"}
	for _, version := range []string{"base", "current"} {
		for sample := 1; sample <= 6; sample++ {
			rows = append(rows, fmt.Sprintf("%s,%d,Dispatch/update/native,225,64,2", version, sample))
		}
	}
	r := runner{root: root, command: func(_ string, args ...string) (string, error) {
		if args[3] == strings.Repeat("a", 40) {
			return "cmd/ormgen/v0.6.1\nv0.7.0", nil
		}
		return "v0.8.0", nil
	}}
	return r, root, meta, rows
}

// writeFixture persists metadata and samples for isolated history tests.
func writeFixture(t *testing.T, root, meta string, rows []string) {
	t.Helper()
	write(t, filepath.Join(root, "environment.txt"), meta)
	write(t, filepath.Join(root, "samples.csv"), strings.Join(rows, "\n"))
}

// write creates parent directories to keep test fixture setup concise.
func write(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

// TestHistory validates the paired data contract and malformed-input branches.
func TestHistory(t *testing.T) {
	cases := []struct {
		name, want string
		change     func(*string, *[]string)
	}{
		{"complete", "", func(*string, *[]string) {}},
		{"incomplete", "Incomplete", func(_ *string, rows *[]string) { *rows = (*rows)[:len(*rows)-1] }},
		{"empty", "Incomplete", func(_ *string, rows *[]string) { *rows = (*rows)[:1] }},
		{"smoke", "Smoke", func(meta *string, _ *[]string) { *meta = strings.ReplaceAll(*meta, "6 samples", "1 samples") }},
		{"commits", "two revisions", func(meta *string, _ *[]string) { *meta = strings.ReplaceAll(*meta, "Harness", "Missing") }},
		{"settings", "sample settings", func(meta *string, _ *[]string) { *meta = strings.ReplaceAll(*meta, "samples", "runs") }},
		{"toolchain", "toolchain", func(meta *string, _ *[]string) { *meta = strings.ReplaceAll(*meta, "go version", "compiler") }},
		{"nan", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], "225", "NaN") }},
		{"infinity", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], "225", "+Inf") }},
		{"negative", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], ",64,", ",-1,") }},
		{"zero time", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], "225", "0") }},
		{"invalid time", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], "225", "invalid") }},
		{"order", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], ",6,", ",1,") }},
		{"version", "Invalid", func(_ *string, rows *[]string) { (*rows)[12] = strings.ReplaceAll((*rows)[12], "current", "other") }},
		{"columns", "column", func(_ *string, rows *[]string) { (*rows)[0] = strings.ReplaceAll((*rows)[0], "B/op", "bytes") }},
		{"malformed CSV", "wrong number", func(_ *string, rows *[]string) { (*rows)[12] += ",extra" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, root, meta, rows := fixture(t)
			tc.change(&meta, &rows)
			writeFixture(t, root, meta, rows)
			result, err := r.history(root)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			series := result["series"].(map[string]map[string][][3]float64)
			if got := series["Dispatch/update"]["base"]; len(got) != 6 || got[0] != [3]float64{225, 64, 2} {
				t.Fatal(got)
			}
		})
	}
}

// TestHistoryMarkdownFallback preserves compatibility with committed RESULTS.md files.
func TestHistoryMarkdownFallback(t *testing.T) {
	r, root, meta, rows := fixture(t)
	writeFixture(t, root, meta, rows)
	want, err := r.history(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "environment.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "RESULTS.md"), "# Results\n\n- "+strings.ReplaceAll(strings.TrimSpace(meta), "\n", "\n- ")+"\n")
	got, err := r.history(root)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("fallback: %v, %v", got, err)
	}
}

// TestRelease rejects missing or ambiguous root tags and propagates Git failures.
func TestRelease(t *testing.T) {
	for _, tags := range []string{"cmd/ormgen/v0.6.1", "v0.7.0\nv0.8.0", "v0.8.0-rc1"} {
		r := runner{command: func(string, ...string) (string, error) { return tags, nil }}
		if _, err := r.release("HEAD"); err == nil || !strings.Contains(err.Error(), "one ORM release tag") {
			t.Fatal(err)
		}
	}
	r := runner{command: func(string, ...string) (string, error) { return "", errors.New("git failed") }}
	if _, err := r.release("HEAD"); err == nil || err.Error() != "git failed" {
		t.Fatal(err)
	}
	r, root, meta, rows := fixture(t)
	writeFixture(t, root, meta, rows)
	r.command = func(string, ...string) (string, error) { return "v0.8.0", nil }
	if _, err := r.history(root); err == nil || !strings.Contains(err.Error(), "distinct") {
		t.Fatal(err)
	}
}

// TestOptions ensures output-before-history remains a supported command line.
func TestOptions(t *testing.T) {
	for _, args := range [][]string{{"out", "--history", "past"}, {"--history", "past", "out"}, {"out", "--history=past"}} {
		out, history, err := options("/repo", args)
		if err != nil || !filepath.IsAbs(out) || history != "past" {
			t.Fatalf("%v: %s %s %v", args, out, history, err)
		}
	}
	for _, args := range [][]string{nil, {"out", "--history"}, {"out", "--invalid"}, {"out", "extra"}} {
		if _, _, err := options("/repo", args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if err := Run(t.Context(), "/repo", []string{"--help"}); err != nil {
		t.Fatal(err)
	}
}

// TestRun publishes the original JSON fields only after both suites validate.
func TestRun(t *testing.T) {
	for _, mode := range []string{"success", "dirty", "changed", "revision", "unverified", "empty", "bad json", "trailing", "wrong pin", "failed", "missing pin"} {
		t.Run(mode, func(t *testing.T) {
			r, root, meta, rows := fixture(t)
			history := filepath.Join(root, "history")
			writeFixture(t, history, meta, rows)
			module := "module models\nrequire (\n goforj.dev/orm v0.8.0\n)\n"
			if mode == "missing pin" {
				module = "module models\n"
			}
			write(t, filepath.Join(root, "benchmarks/models/go.mod"), module)
			dest := filepath.Join(root, "output")
			for _, name := range []string{"history", "extended", "alternatives"} {
				write(t, filepath.Join(dest, name+".json"), "previous\n")
			}
			original := r.command
			statusCalls, revisions, goCalls := 0, 0, 0
			r.command = func(dir string, args ...string) (string, error) {
				if args[0] == "git" {
					switch args[1] {
					case "tag":
						return original(dir, args...)
					case "rev-parse":
						revisions++
						if mode == "revision" && revisions == 2 {
							return "different", nil
						}
						return strings.Repeat("d", 40), nil
					case "status":
						statusCalls++
						if mode == "dirty" || (mode == "changed" && statusCalls == 2) {
							return " M input", nil
						}
						return "", nil
					}
				}
				goCalls++
				if filepath.Base(dir) == "extended" && strings.Join(args[6:], " ") != "-samples 8 -iterations 100" {
					t.Fatalf("arguments: %v", args)
				}
				if mode == "failed" && goCalls == 2 {
					return "", errors.New("measurement failed")
				}
				data := `{"environment":{"orm":"v0.8.0"},"results":[{"verified":true}],"large":9007199254740993}`
				if goCalls == 2 {
					switch mode {
					case "unverified":
						data = strings.ReplaceAll(data, "true", "false")
					case "empty":
						data = `{"results":[]}`
					case "bad json":
						data = "{"
					case "trailing":
						data += `{}`
					case "wrong pin":
						data = strings.ReplaceAll(data, "v0.8.0", "v0.9.0")
					}
				}
				write(t, args[5], data)
				return "", nil
			}
			err := r.run([]string{dest, "--history", history})
			if mode == "success" && err != nil {
				t.Fatal(err)
			}
			if mode != "success" && err == nil {
				t.Fatal("expected failure")
			}
			for _, name := range []string{"history", "extended", "alternatives"} {
				data, err := os.ReadFile(filepath.Join(dest, name+".json"))
				if err != nil {
					t.Fatal(err)
				}
				if mode != "success" {
					if string(data) != "previous\n" {
						t.Fatalf("overwrote %s after failure", name)
					}
				} else {
					if !json.Valid(data) {
						t.Fatalf("invalid %s", name)
					}
					if name != "history" && (!strings.Contains(string(data), `"revision": "`+strings.Repeat("d", 40)) || !strings.Contains(string(data), "9007199254740993")) {
						t.Fatalf("lost report fields: %s", data)
					}
				}
			}
			entries, err := os.ReadDir(dest)
			if err != nil || len(entries) != 3 {
				t.Fatalf("staging cleanup: %v %v", entries, err)
			}
		})
	}
}
