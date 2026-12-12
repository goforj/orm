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
