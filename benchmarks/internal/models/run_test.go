package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestWorkloadCommand keeps reads and in-memory SQLite free of coordination overhead.
func TestWorkloadCommand(t *testing.T) {
	for database := range engines {
		for _, op := range operations {
			args := workloadCommand(database, op, 1000, 0)
			writes := slices.Contains([]string{"insert", "update", "delete", "mixed"}, op)
			if database != "sqlite" && writes {
				if !slices.Equal(args, []string{"models", "turns", op, "1000", turnOrder(0, op, 1000)}) {
					t.Fatal(database, args)
				}
			} else if args[0] != "sh" || !slices.Equal(args[4:], []string{op, "1000"}) {
				t.Fatal(database, args)
			}
		}
	}
}

// TestRoundCollection rejects partial output before it can affect the schedule.
func TestRoundCollection(t *testing.T) {
	for _, fault := range []string{"", "failed", "short", "order", "malformed", "workload", "version", "checksum", "state"} {
		t.Run("fault="+fault, func(t *testing.T) {
			r := report{Database: "postgres", Iterations: 5}
			exec := func(args ...string) (string, error) {
				if args[0] == "sh" {
					args = args[2:]
				}
				op := args[2]
				var lines []string
				for _, c := range args[len(args)-len(clients):] {
					m := expectedResults(5)[op]
					m.NS, m.Bytes, m.Allocs, m.Engine = 12, 24, 1, "16.16"
					if op == "delete" && c == "orm" {
						switch fault {
						case "failed":
							return "", errors.New("failed")
						case "short":
							continue
						case "order":
							c = "raw"
						case "malformed":
							lines = append(lines, c+" {")
							continue
						case "workload":
							op = "find"
						case "version":
							m.Engine = "16.15"
						case "checksum":
							m.Sum++
						case "state":
							m.State = "wrong"
						}
					}
					data, err := json.Marshal(map[string]sample{op: m})
					if err != nil {
						t.Fatal(err)
					}
					lines = append(lines, c+" "+string(data))
				}
				return strings.Join(lines, "\n"), nil
			}
			err := r.collectRound(exec, 0)
			if fault != "" {
				if err == nil || len(r.Runs) != 0 {
					t.Fatalf("accepted %q: %v", fault, r.Runs)
				}
			} else if err != nil || len(r.Runs) != len(clients) {
				t.Fatal(err)
			}
		})
	}
}

// validSnapshot supplies a complete four-engine capture without requiring a Docker daemon.
func validSnapshot(t *testing.T) (string, snapshot) {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "benchmarks/models")
	hash, err := fingerprint(root)
	if err != nil {
		t.Fatal(err)
	}
	pins, err := versions(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pgx", "mysql", "sqlite3", "goforjSQLite"} {
		if !strings.HasPrefix(pins[name], "v") {
			t.Fatal("missing driver version", name)
		}
	}
	src, err := examples(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot{Revision: strings.Repeat("a", 40), Examples: src}
	engines := map[string]string{"postgres": "16.16", "mysql": "8.4.1", "mariadb": "11.8.1-MariaDB", "sqlite": "2026-01-01 " + strings.Repeat("a", 64)}
	for _, db := range s.targets() {
		r := db.data
		*r = report{Database: db.name, CPU: "cpu", Arch: "arm64", SQLite: "3.50", Date: "2026-01-01", Versions: pins, Fingerprint: hash, Schedule: schedule, Iterations: iterations, Statements: validStatements(db.name), Engine: engines[db.name]}
		r.BooleanCount = validBooleanCount(db.name, rounds, iterations)
		for i := 0; i < rounds*len(clients); i++ {
			r.Runs = append(r.Runs, validRun(i, iterations))
		}
	}
	s.SQLite.Driver = mattnDriver
	return root, s
}

// TestOfflineCheck rejects invalid inputs even when the rest of the snapshot is intact.
func TestOfflineCheck(t *testing.T) {
	root, s := validSnapshot(t)
	path := filepath.Join(t.TempDir(), "results.json")
	if err := save(path, &s); err != nil {
		t.Fatal(err)
	}
	check := func() error { return Run(t.Context(), root, []string{"--check", path}) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*report){
		"inputs":   func(r *report) { r.Fingerprint = "old" },
		"schedule": func(r *report) { r.Schedule = "old" },
		"engine":   func(r *report) { r.Engine = "unknown" },
		"empty":    func(r *report) { r.Arch = " " },
		"sql":      func(r *report) { r.Statements = nil },
		"boolean":  func(r *report) { r.BooleanCount = nil },
		"missing":  func(r *report) { r.Runs = r.Runs[1:] },
		"order":    func(r *report) { r.Runs[0].Client = "orm" },
	} {
		copy := s.Postgres
		copy.Runs = append([]run(nil), copy.Runs...)
		change(&copy)
		if err := copy.verify("postgres", s.Postgres.Fingerprint, s.Postgres.Versions); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	s.Revision = "not a revision"
	if err := save(path, &s); err != nil {
		t.Fatal(err)
	}
	if err := check(); err == nil {
		t.Fatal("invalid revision accepted")
	}
}

// TestOptions checks paths before expensive measurements begin.
func TestOptions(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"--smoke", "path"}, {"--bad"}, {"--update"}, {"--check", "a", "b"}} {
		if _, _, err := options(root, args, "results.json"); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	dir := filepath.Join(root, "benchmarks/models")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "charts.mjs"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"--check"}, {"--update", root}, {"--smoke"}} {
		mode, path, err := options(root, args, "results.json")
		if err != nil || mode != "--smoke" && path != filepath.Join(dir, "results.json") {
			t.Fatal(fmt.Sprint(args), path, err)
		}
	}
}
