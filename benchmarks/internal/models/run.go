package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
)

type snapshot struct {
	Revision string                       `json:"revision"`
	Examples map[string]map[string]string `json:"examples"`
	Postgres report                       `json:"postgres,omitzero"`
	MySQL    report                       `json:"mysql,omitzero"`
	MariaDB  report                       `json:"mariadb,omitzero"`
	SQLite   report                       `json:"sqlite"`
	SQLite3  report                       `json:"sqlite3,omitzero"`
}

type target struct {
	name string
	data *report
}

// targets keeps the engine order deterministic and runs only one server at a time.
func (s *snapshot) targets() []target {
	return []target{{"postgres", &s.Postgres}, {"mysql", &s.MySQL}, {"mariadb", &s.MariaDB}, {"sqlite", &s.SQLite}}
}

// Run verifies one saved snapshot or measures the selected databases on a shared worker.
func Run(ctx context.Context, root string, args []string) error {
	sqliteOnly := len(args) > 0 && args[0] == "--sqlite"
	if sqliteOnly {
		args = args[1:]
	}
	filename := "results.json"
	if sqliteOnly {
		filename = "sqlite.json"
	}
	mode, path, err := options(root, args, filename)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "benchmarks/models")
	hash, err := fingerprint(root)
	if err != nil {
		return err
	}
	pins, err := versions(dir)
	if err != nil {
		return err
	}
	source, err := examples(dir)
	if err != nil {
		return err
	}
	s := snapshot{Examples: source}
	targets := s.targets()
	if sqliteOnly {
		targets = []target{{"sqlite", &s.SQLite}}
	}
	if mode == "--check" {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var saved snapshot
		if err := json.Unmarshal(data, &saved); err != nil {
			return err
		}
		if !reflect.DeepEqual(saved.Examples, source) || !regexp.MustCompile("^[a-f0-9]{40}$").MatchString(saved.Revision) {
			return errors.New("invalid snapshot revision or client examples")
		}
		s = saved
		if sqliteOnly {
			if s.hasNetworkReports() {
				return errors.New("unexpected network results in SQLite snapshot")
			}
			if err := s.verifyPair(); err != nil {
				return err
			}
			targets = append(targets, target{"sqlite", &s.SQLite3})
		} else if s.SQLite.Driver != mattnDriver || !reflect.ValueOf(s.SQLite3).IsZero() {
			return errors.New("expected the four-engine snapshot with go-sqlite3")
		}
	} else {
		smoke := mode == "--smoke"
		if !smoke {
			s.Revision, err = revision(root)
			if err != nil {
				return err
			}
		}
		cmd := docker(dir)
		image, err := cmd(ctx, "build", "-q", ".")
		if err != nil {
			return err
		}
		cpu := hostCPU()
		err = measure(ctx, cmd, image, targets, func(t target, exec execute) error {
			*t.data = report{Database: t.name, Versions: pins, Fingerprint: hash, CPU: cpu}
			if t.name != "sqlite" {
				return t.data.collect(exec, smoke)
			}
			s.SQLite3 = s.SQLite
			s.SQLite.Driver, s.SQLite3.Driver = goForjDriver, mattnDriver
			return collectReports([]collection{sqliteCollection(&s.SQLite, exec), sqliteCollection(&s.SQLite3, exec)}, smoke)
		})
		if err != nil {
			return err
		}
		if err := s.verifyPair(); err != nil {
			return err
		}
		targets = append(targets, target{"sqlite", &s.SQLite3})
		if smoke {
			return nil
		}
		after, err := fingerprint(root)
		if err != nil {
			return err
		}
		head, err := revision(root)
		if err != nil {
			return err
		}
		if after != hash || head != s.Revision {
			return errors.New("benchmark inputs changed during measurement")
		}
	}
	for _, t := range targets {
		if err := t.data.verify(t.name, hash, pins); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if mode != "--check" {
		if err := s.publish(path, sqliteOnly); err != nil {
			return err
		}
	}
	fmt.Printf("Verified %d primary samples and %d Boolean Count diagnostic samples.\n", len(targets)*rounds*len(clients)*len(operations), len(targets)*rounds*len(booleanClients))
	return nil
}

// options keeps local measurements separate from intentional docs refreshes.
func options(root string, args []string, filename string) (string, string, error) {
	local := filepath.Join(root, "benchmarks/models", filename)
	if len(args) == 0 {
		return "", local, nil
	}
	if len(args) == 1 && args[0] == "--smoke" {
		return args[0], "", nil
	}
	if len(args) <= 2 {
		switch args[0] {
		case "--check":
			if len(args) == 2 {
				local = args[1]
			}
			return args[0], local, nil
		case "--update":
			docs := filepath.Join(root, "../goforj-docs")
			if len(args) == 2 {
				docs = args[1]
			}
			dir := filepath.Join(docs, "benchmarks/models")
			if _, err := os.ReadFile(filepath.Join(dir, "charts.mjs")); err != nil {
				return "", "", err
			}
			return args[0], filepath.Join(dir, filename), nil
		}
	}
	return "", "", errors.New("usage: bench models [--sqlite] [--smoke | --update [docs-root] | --check [file]]")
}

// save keeps the last verified snapshot intact if encoding or writing fails.
func save(path string, s *snapshot) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".results-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	err = enc.Encode(s)
	if err == nil {
		err = tmp.Chmod(0644)
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
