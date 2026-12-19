// Package ormtest creates fixtures and checks query results in Go tests.
// Pass the transaction session when the test needs to see uncommitted writes.
package ormtest

import (
	"context"
	"testing"

	"goforj.dev/orm"
)

// Insert persists a fixture and returns the model with its generated key.
func Insert[T interface{ Query(orm.DB) Q }, Q interface {
	Insert(context.Context, *T) error
}](t testing.TB, db orm.DB, row T) T {
	t.Helper()
	if err := row.Query(db).Insert(t.Context(), &row); err != nil {
		t.Fatalf("insert fixture %T: %v", row, err)
	}
	return row
}

// First returns the first matching record and fails if the query finds none.
func First[T any](t testing.TB, q interface {
	First(context.Context) (T, error)
}) T {
	t.Helper()
	row, err := q.First(t.Context())
	if err != nil {
		t.Fatalf("first %T: %v", q, err)
	}
	return row
}

// All loads matching records, allowing an empty result.
func All[T any](t testing.TB, q interface {
	All(context.Context) ([]T, error)
}) []T {
	t.Helper()
	rows, err := q.All(t.Context())
	if err != nil {
		t.Fatalf("load %T: %v", q, err)
	}
	return rows
}

// RequireCount checks the number of rows matching the supplied query.
func RequireCount(t testing.TB, q interface {
	Count(context.Context) (int64, error)
}, want int64) {
	t.Helper()
	got, err := q.Count(t.Context())
	if err != nil {
		t.Fatalf("count %T: %v", q, err)
	}
	if got != want {
		t.Fatalf("count %T: got %d, want %d", q, got, want)
	}
}

// existenceQuery supports filtered existence checks without fetching rows.
type existenceQuery interface {
	Exists(context.Context) (bool, error)
}

// RequireExists requires at least one matching row.
func RequireExists(t testing.TB, q existenceQuery) {
	t.Helper()
	requireExistence(t, q, true)
}

// RequireMissing requires that no row matches the supplied query.
func RequireMissing(t testing.TB, q existenceQuery) {
	t.Helper()
	requireExistence(t, q, false)
}

// requireExistence distinguishes query failures from empty results.
func requireExistence(t testing.TB, q existenceQuery, want bool) {
	t.Helper()
	got, err := q.Exists(t.Context())
	if err != nil {
		t.Fatalf("check existence %T: %v", q, err)
	}
	if got != want {
		t.Fatalf("exists %T: got %t, want %t", q, got, want)
	}
}
