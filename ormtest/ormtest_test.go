package ormtest_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/ormtest"
)

// failure captures fatal diagnostics without aborting the parent test.
type failure struct {
	testing.TB
	message string
}

// Fatalf records the failure at the assertion boundary.
func (f *failure) Fatalf(format string, args ...any) { f.message = fmt.Sprintf(format, args...) }

// broken represents a failed query independently of a database driver.
type broken struct{ err error }

// Query makes broken usable as a fixture.
func (b broken) Query(orm.DB) broken { return b }

// Insert simulates a write failure.
func (b broken) Insert(context.Context, *broken) error { return b.err }

// First simulates a read failure.
func (b broken) First(context.Context) (broken, error) { return broken{}, b.err }

// All simulates a read failure.
func (b broken) All(context.Context) ([]broken, error) { return nil, b.err }

// Count simulates a count failure.
func (b broken) Count(context.Context) (int64, error) { return 0, b.err }

// Exists simulates a failed existence query.
func (b broken) Exists(context.Context) (bool, error) { return false, b.err }

// TestDiagnostics ensures database errors cannot pass as empty results.
func TestDiagnostics(t *testing.T) {
	q := broken{errors.New("offline")}
	for _, tc := range []struct {
		name, want string
		check      func(testing.TB)
	}{
		{"insert", "offline", func(t testing.TB) { ormtest.Insert(t, orm.DB{}, q) }},
		{"first", "offline", func(t testing.TB) { ormtest.First(t, q) }},
		{"all", "offline", func(t testing.TB) { ormtest.All(t, q) }},
		{"count", "offline", func(t testing.TB) { ormtest.RequireCount(t, q, 0) }},
		{"missing", "offline", func(t testing.TB) { ormtest.RequireMissing(t, q) }},
		{"wrong count", "got 0, want 1", func(t testing.TB) { ormtest.RequireCount(t, broken{}, 1) }},
		{"wrong existence", "got false, want true", func(t testing.TB) { ormtest.RequireExists(t, broken{}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &failure{TB: t}
			tc.check(f)
			if !strings.Contains(f.message, tc.want) {
				t.Fatal(f.message)
			}
		})
	}
}
