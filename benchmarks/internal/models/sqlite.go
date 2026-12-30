package models

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
)

const (
	goForjDriver = "goforj.dev/sqlite"
	mattnDriver  = "github.com/mattn/go-sqlite3"
)

// sqliteCollection applies one driver to version probes, traces, measurements and diagnostics.
func sqliteCollection(r *report, exec execute) collection {
	return collection{r, func(args ...string) (string, error) {
		return exec(append([]string{"env", "MODEL_SQLITE_DRIVER=" + r.Driver}, args...)...)
	}}
}

// hasNetworkReports detects data that would be ignored in a SQLite-only check.
func (s *snapshot) hasNetworkReports() bool {
	return !reflect.ValueOf(s.Postgres).IsZero() || !reflect.ValueOf(s.MySQL).IsZero() || !reflect.ValueOf(s.MariaDB).IsZero()
}

// verifyPair rejects comparisons that changed the driver and the measured work at the same time.
func (s *snapshot) verifyPair() error {
	a, b := &s.SQLite, &s.SQLite3
	if a.Driver != goForjDriver || b.Driver != mattnDriver {
		return errors.New("expected GoForj SQLite and go-sqlite3 reports in that order")
	}
	if a.Engine != b.Engine || a.SQLite != b.SQLite || a.CPU != b.CPU || a.Arch != b.Arch {
		return errors.New("SQLite reports have different engines or hosts")
	}
	if !reflect.DeepEqual(a.Statements, b.Statements) || a.BooleanCount == nil || b.BooleanCount == nil || !reflect.DeepEqual(a.BooleanCount.Statements, b.BooleanCount.Statements) {
		return errors.New("SQLite reports have missing or different SQL traces")
	}
	return nil
}

// publish keeps the four-engine go-sqlite3 snapshot reproducible alongside the paired SQLite run.
func (s *snapshot) publish(path string, sqliteOnly bool) error {
	pair := snapshot{Revision: s.Revision, Examples: s.Examples, SQLite: s.SQLite, SQLite3: s.SQLite3}
	pairPath := filepath.Join(filepath.Dir(path), "sqlite.json")
	if err := save(pairPath, &pair); err != nil {
		return err
	}
	fmt.Println("Wrote", pairPath)
	if sqliteOnly {
		return nil
	}
	standard := *s
	standard.SQLite, standard.SQLite3 = s.SQLite3, report{}
	if err := save(path, &standard); err != nil {
		return err
	}
	fmt.Println("Wrote", path)
	return nil
}
