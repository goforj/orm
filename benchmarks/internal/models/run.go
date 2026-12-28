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
	Postgres report                       `json:"postgres"`
	MySQL    report                       `json:"mysql"`
	MariaDB  report                       `json:"mariadb"`
	SQLite   report                       `json:"sqlite"`
}

type target struct {
	name string
	data *report
}

// targets keeps the engine order deterministic and runs only one server at a time.
func (s *snapshot) targets() []target {
	return []target{{"postgres", &s.Postgres}, {"mysql", &s.MySQL}, {"mariadb", &s.MariaDB}, {"sqlite", &s.SQLite}}
}

// Run checks an existing snapshot or measures all engines before replacing any output.
func Run(ctx context.Context, root string, args []string) error {
	mode, path, err := options(root, args)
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
		err = measure(ctx, cmd, image, s.targets(), func(t target, exec execute) error {
			*t.data = report{Database: t.name, Versions: pins, Fingerprint: hash, CPU: cpu}
			return t.data.collect(exec, smoke)
		})
		if err != nil {
			return err
		}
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
	for _, t := range s.targets() {
		if err := t.data.verify(t.name, hash, pins); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if mode != "--check" {
		if err := save(path, &s); err != nil {
			return err
		}
		fmt.Println("Wrote", path)
	}
	fmt.Printf("Verified %d primary samples and %d Boolean Count diagnostic samples.\n", len(engines)*rounds*len(clients)*len(operations), len(engines)*rounds*len(booleanClients))
	return nil
}

// options keeps local measurements separate from intentional docs refreshes.
func options(root string, args []string) (string, string, error) {
	local := filepath.Join(root, "benchmarks/models/results.json")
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
			return args[0], filepath.Join(dir, "results.json"), nil
		}
	}
	return "", "", errors.New("usage: bench models [--smoke | --update [docs-root] | --check [results.json]]")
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
