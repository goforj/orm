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
		if _, _, ok := batchColumn(args, 1, SQLite, nil); ok {
			t.Fatalf("accepted ambiguous values %v", args)
		}
	}
	for _, dialect := range []Dialect{SQLite, Postgres} {
		if _, positions, ok := batchColumn([]any{int64(42), "up", int64(42), "up"}, 2, dialect, nil); !ok || positions != nil {
			t.Fatal("expected identical inputs", dialect, positions)
		}
	}
	args := []any{"a", int64(9), "a", int64(7), "b", int64(8)}
	col, positions, ok := batchColumn(args, 2, SQLite, nil)
	if !ok || col != 1 || len(positions) != 3 || positions[int64(7)] != 1 || positions[int64(8)] != 2 {
		t.Fatal(col, positions, ok)
	}
	if _, _, ok := batchColumn(args, 2, Postgres, nil); ok {
		t.Fatal("a PostgreSQL trigger can rewrite the input")
	}
}

// TestBatchIndexReuse exercises invalid candidates between successful chunks.
func TestBatchIndexReuse(t *testing.T) {
	scratch := map[any]int{"stale": 12}
	for _, inputs := range [][]any{
		{"same", "a", "other", "b", "same", "c"},
		{int64(1), "c", int64(1), "a", int64(2), "b"},
		{nil, "b", nil, "c", nil, "a"},
	} {
		column, index, ok := batchColumn(inputs, 2, SQLite, scratch)
		if !ok || column != 1 || len(index) != 3 {
			t.Fatal(column, index, ok)
		}
		for i := range 3 {
			if pos, found := index[inputs[2*i+1]]; !found || pos != i {
				t.Fatal("stale input position", i, index)
			}
		}
	}
	if _, index, ok := batchColumn([]any{int64(1), int64(2), int64(1)}, 1, SQLite, scratch); ok || index != nil {
		t.Fatal("used a partial key index for duplicates", index)
	}
	if _, index, ok := batchColumn([]any{"a", "a"}, 1, SQLite, scratch); !ok || index != nil {
		t.Fatal("identical inputs should not use an earlier index", index)
	}
}
