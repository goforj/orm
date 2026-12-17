package orm

import "testing"

// TestBatchColumn rejects ambiguous bindings before they reach key readback.
func TestBatchColumn(t *testing.T) {
	for _, args := range [][]any{
		{[]byte("opaque"), []byte("opaque")},
		{"1", int64(1)},
		{nil, "two"},
		{"one", "two", "one"},
		{int64(1), []byte("two")},
		{true, false},
	} {
		if _, _, ok := batchColumn(args, 1, SQLite); ok {
			t.Fatalf("accepted ambiguous values %v", args)
		}
	}
	for _, dialect := range []Dialect{SQLite, Postgres} {
		if _, positions, ok := batchColumn([]any{int64(42), "up", int64(42), "up"}, 2, dialect); !ok || positions != nil {
			t.Fatal("expected identical inputs", dialect, positions)
		}
	}
	args := []any{"a", int64(9), "a", int64(7), "b", int64(8)}
	col, positions, ok := batchColumn(args, 2, SQLite)
	if !ok || col != 1 || len(positions) != 3 || positions[int64(7)] != 1 || positions[int64(8)] != 2 {
		t.Fatal(col, positions, ok)
	}
	if _, _, ok := batchColumn(args, 2, Postgres); ok {
		t.Fatal("a PostgreSQL trigger can rewrite the input")
	}
}
