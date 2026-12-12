package native

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// TestCapturedArguments ensures query reuse cannot change a caller's slice or binary values.
func TestCapturedArguments(t *testing.T) {
	db := DB{cfg: &Config{Dialect: Postgres}}
	model := Model[int]{Columns: []string{"id"}}
	b := []byte("abc")
	args := []any{b}
	q := model.Query(db)
	direct := q.Where("id = ?", args...)
	if &args[0].([]byte)[0] != &b[0] {
		t.Fatal("caller slice mutated")
	}
	set := q.Where("id IN ?", [][]byte{b})
	b[0] = 'X'
	args[0] = nil
	for _, source := range []Query[int]{direct, set} {
		for _, item := range []Query[int]{source, source.Where("id <> ?", 1), source} {
			var sql strings.Builder
			values, err := item.filtersSQL(t.Context(), &sql, nil)
			if err != nil || !reflect.DeepEqual(values[0], []byte("abc")) || len(values) != len(item.filters) {
				t.Fatal(values, err)
			}
		}
	}
}

// hookedChild represents a record whose callback may retain a pointer into the scan buffer.
type hookedChild struct{ parent *int }

// AfterFind marks rows that must be copied before attachment.
func (*hookedChild) AfterFind(context.Context, DB) error { return nil }

// TestHookedAttachment keeps nullable and hook-owned children out of the fast path.
func TestHookedAttachment(t *testing.T) {
	id := 1
	rows := []hookedChild{{&id}, {nil}}
	grouped, spans := groupRelated(rows, func(c *hookedChild) *int { return c.parent }, 2)
	if len(grouped) != 1 || &grouped[0] == &rows[0] || spans[id] != (childSpan{0, 1}) {
		t.Fatal(grouped, spans)
	}
}

// TestNamedBuffers preserves a named slice's type and nil state while callers reuse its backing array.
func TestNamedBuffers(t *testing.T) {
	type payload []byte
	input := payload("abc")
	args := cloneArgs([]any{input, payload(nil), payload{}, nil})
	input[0] = 'z'
	if !reflect.DeepEqual(args, []any{payload("abc"), payload(nil), payload{}, nil}) {
		t.Fatal(args)
	}
}

// TestKeyListValidation checks hand-written bindings and combined parameter counts before execution.
func TestKeyListValidation(t *testing.T) {
	type pair [2]int
	type query struct{ Bound[int, pair, query] }
	db := DB{cfg: &Config{Dialect: SQLite}}
	model := Model[int]{Name: "pairs", Columns: []string{"a", "b"}, Keys: []string{"a", "b"}}
	bind := func(parts func(pair) []any) query {
		return Bind(db, &model, parts, func(b Bound[int, pair, query]) query { return query{b} })
	}
	ids := []pair{{1, 2}}
	if bind(nil).WhereIDs(ids).err == nil {
		t.Fatal("missing key adapter")
	}
	if bind(func(pair) []any { return []any{1} }).WhereIDs(ids).err == nil {
		t.Fatal("partial key")
	}
	q := bind(func(k pair) []any { return []any{k[0], k[1]} })
	if q.WhereIDs(make([]pair, 500)).err == nil {
		t.Fatal("exceeded dialect budget")
	}
	full := q.Where("a > ?", 0).WhereIDs(make([]pair, 499))
	if _, n, err := full.Inspect(t.Context()); err != nil || n != 999 {
		t.Fatal(n, err)
	}
	if _, _, err := q.Where("a BETWEEN ? AND ?", 0, 2).WhereIDs(make([]pair, 499)).Inspect(t.Context()); err == nil {
		t.Fatal("ignored preceding placeholders")
	}
	model.Keys[1] = "missing"
	if q.WhereIDs(ids).err == nil {
		t.Fatal("unmapped key column")
	}
	model.Keys[1], model.Columns[1] = "bad name", "bad name"
	if _, _, err := q.WhereIDs(ids).Inspect(t.Context()); err == nil {
		t.Fatal("invalid mapped identifier")
	}
}
