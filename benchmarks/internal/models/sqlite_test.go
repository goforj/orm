package models

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// TestSQLiteDriverSchedule guards against coupling a driver's turn to a client's starting position.
func TestSQLiteDriverSchedule(t *testing.T) {
	type slot struct {
		first             int
		direction, client string
	}
	for _, op := range operations {
		seen := map[slot]int{}
		for round := range rounds {
			first := driverIndex(round, 0, 2)
			if first == driverIndex(round, 1, 2) || driverIndex(round, 0, 1) != 0 {
				t.Fatal("invalid driver rotation", round)
			}
			seen[slot{first, workloadOrder(round)[0], clientOrder(round, op)[0]}]++
		}
		if len(seen) != rounds {
			t.Fatalf("%s: unbalanced starting positions: %v", op, seen)
		}
	}
}

// TestSQLiteDriverSelection requires the actual pool identity before accepting a trace.
func TestSQLiteDriverSelection(t *testing.T) {
	for _, driver := range []string{goForjDriver, mattnDriver} {
		for _, version := range []string{"", "[]", `["3.54.1","arm64"]`, `["3.54.1","arm64","other"]`, `["3.54.1","arm64","` + driver + `","other"]`, `["3.54.1","arm64","` + driver + `"]`} {
			r := report{Database: "sqlite", Driver: driver}
			c := sqliteCollection(&r, func(args ...string) (string, error) {
				if !slices.Equal(args[:2], []string{"env", "MODEL_SQLITE_DRIVER=" + driver}) {
					t.Fatal("lost selection", args)
				}
				if args[3] == "version" {
					return version, nil
				}
				if args[3] != "trace" {
					t.Fatal(args)
				}
				data, err := json.Marshal(validStatements("sqlite")[args[4]])
				return string(data), err
			})
			err := r.prepare(c.exec, 10)
			if (err == nil) != (version == `["3.54.1","arm64","`+driver+`"]`) {
				t.Fatalf("driver %q, version %q: %v", driver, version, err)
			}
		}
	}
}

// TestSQLiteReports rejects comparisons where the workload or the host changed with the driver.
func TestSQLiteReports(t *testing.T) {
	for name, change := range map[string]func(*report){
		"driver":             func(r *report) { r.Driver = goForjDriver },
		"source":             func(r *report) { r.Engine = "other" },
		"version":            func(r *report) { r.SQLite = "other" },
		"architecture":       func(r *report) { r.Arch = "other" },
		"processor":          func(r *report) { r.CPU = "other" },
		"SQL":                func(r *report) { r.Statements["orm"]["find"][0] = "SELECT 2" },
		"missing diagnostic": func(r *report) { r.BooleanCount = nil },
		"predicate":          func(r *report) { r.BooleanCount.Statements["orm"] = "SELECT 3" },
	} {
		s := snapshot{}
		s.SQLite = report{Driver: goForjDriver, Statements: validStatements("sqlite"), BooleanCount: validBooleanCount("sqlite", 1, 10)}
		s.SQLite3 = report{Driver: mattnDriver, Statements: validStatements("sqlite"), BooleanCount: validBooleanCount("sqlite", 1, 10)}
		if err := s.verifyPair(); err != nil {
			t.Fatal(err)
		}
		change(&s.SQLite3)
		if s.verifyPair() == nil {
			t.Error("accepted different", name)
		}
	}
}

// TestSQLiteSnapshots keeps every driver sample in its own report without overwriting network captures.
func TestSQLiteSnapshots(t *testing.T) {
	root, s := validSnapshot(t)
	s.SQLite3 = s.SQLite
	s.SQLite.Driver = goForjDriver
	temp := t.TempDir()
	main, pair := filepath.Join(temp, "results.json"), filepath.Join(temp, "sqlite.json")
	if err := s.publish(main, false); err != nil {
		t.Fatal(err)
	}
	check := func(args ...string) error { return Run(t.Context(), root, args) }
	if err := check("--check", main); err != nil {
		t.Fatal(err)
	}
	if err := check("--sqlite", "--check", pair); err != nil {
		t.Fatal(err)
	}
	if check("--sqlite", "--check", main) == nil || check("--check", pair) == nil {
		t.Fatal("accepted wrong snapshot kind")
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	original := read(main)
	var primary, paired snapshot
	if err := json.Unmarshal(original, &primary); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(read(pair), &paired); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(primary.SQLite, paired.SQLite3) || paired.hasNetworkReports() {
		t.Fatal("snapshots not split by driver and engine")
	}
	if err := save(pair, &s); err != nil {
		t.Fatal(err)
	}
	if check("--sqlite", "--check", pair) == nil {
		t.Fatal("accepted network data in standalone SQLite snapshot")
	}
	s.SQLite3.Runs = s.SQLite3.Runs[1:]
	if err := s.publish(pair, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(original, read(main)) || check("--sqlite", "--check", pair) == nil {
		t.Fatal("lost network results or accepted missing rounds")
	}
}
