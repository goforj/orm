package orm

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
)

// TestKeyFilter retains equality validation and codec snapshots on direct key lookups.
func TestKeyFilter(t *testing.T) {
	model := Model[int]{Columns: []string{"id", "tenant"}}
	base := model.Query(DB{}).Where("tenant = ?", 3)
	key := roundTripKey("first")
	single := keyFilter(model.Query(DB{}), "id", key)
	query := keyFilter(base, "id", key)
	key = "changed"
	for i, q := range []Query[int]{single, query} {
		value, err := q.filters[i].args[0].(driver.Valuer).Value()
		if err != nil || value != ":first" || len(base.filters) != 1 {
			t.Fatal(value, err, base.filters)
		}
	}
	for _, column := range []string{"id", "unknown", "id OR tenant"} {
		for _, stored := range []bool{false, true} {
			if stored {
				model.Storage = map[string]FieldStorage{column: {}}
			} else {
				model.Storage = nil
			}
			if stored && column == "id" {
				got := keyFilter(model.Query(DB{}), column, 1)
				if !errors.Is(got.err, errStoredExpression) || len(got.filters) != 0 {
					t.Fatal(got.err, got.filters)
				}
			}
			got := keyFilter(base, column, 1)
			want := base.Where(column+" = ?", 1)
			if !reflect.DeepEqual(got.filters, want.filters) || !errorsEqual(got.err, want.err) {
				t.Fatalf("%q stored=%v: %v versus %v", column, stored, got.err, want.err)
			}
		}
	}
}

// errorsEqual compares validation errors without depending on allocation identity.
func errorsEqual(a, b error) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Error() == b.Error()
}

// TestSelectTableResolution keeps resolver failures and identifier validation ahead of projection compilation.
func TestSelectTableResolution(t *testing.T) {
	failure := errors.New("table unavailable")
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		for _, name := range []string{"physical_records", "invalid.table"} {
			for _, resolveErr := range []error{nil, failure} {
				calls := 0
				d := DB{cfg: &Config{Dialect: dialect, Table: func(shard, table string) (string, error) {
					calls++
					if table != "records" {
						t.Fatal(table)
					}
					return name, resolveErr
				}}}
				model := Model[int]{Name: "records", Columns: []string{"id"}}
				text, _, err := selectFields(t.Context(), model.Query(d), d, "", false, model.Columns, nil)
				if calls != 1 {
					t.Fatal(calls)
				}
				if resolveErr != nil || !validIdentifier(name) {
					if err == nil || text != "" || resolveErr != nil && !errors.Is(err, resolveErr) {
						t.Fatal(text, err)
					}
					continue
				}
				quoted, _ := d.quote(name)
				column, _ := d.quote("id")
				if err != nil || text != "SELECT "+column+" FROM "+quoted {
					t.Fatal(text, err)
				}
			}
		}
	}
}

// TestIndexLinks preserves repeated pairs, shared targets and both key decoding failures.
func TestIndexLinks(t *testing.T) {
	type link struct{ owner, target int }
	links := []link{{1, 8}, {2, 9}, {3, 8}, {1, 8}}
	source := func(l *link) (int, error) { return l.owner, nil }
	dest := func(l *link) (int, error) { return l.target, nil }
	owners, counts, err := indexLinks(links, source, dest)
	if err != nil || !reflect.DeepEqual(owners, map[int][]int{8: {1, 3, 1}, 9: {2}}) ||
		!reflect.DeepEqual(counts, map[int]int{1: 2, 2: 1, 3: 1}) {
		t.Fatal(owners, counts, err)
	}
	badKey := errors.New("invalid link key")
	reject := func(*link) (int, error) { return 0, badKey }
	if _, _, err := indexLinks(links, reject, dest); !errors.Is(err, badKey) {
		t.Fatal(err)
	}
	if _, _, err := indexLinks(links, source, reject); !errors.Is(err, badKey) {
		t.Fatal(err)
	}
}

// TestStandaloneValueFilter keeps caller buffers and sibling predicates independent.
func TestStandaloneValueFilter(t *testing.T) {
	model := Model[int]{Name: "items", Columns: []string{"id", "name"}}
	for _, dialect := range []Dialect{SQLite, MySQL, Postgres} {
		db := DB{cfg: &Config{Dialect: dialect}}
		input := []byte("first")
		args := []any{input}
		base := model.Query(db).Where("name = ?", args...)
		args[0] = nil
		input[0] = 'X'
		left, right := keyFilter(base, "id", 1), keyFilter(base, "id", 2)
		for i, q := range []Query[int]{base, left, right, base} {
			_, values, err := selectFields(t.Context(), q, db, "", false, model.Columns, nil)
			want := []any{[]byte("first")}
			if i == 1 || i == 2 {
				want = append(want, i)
			}
			if err != nil || !reflect.DeepEqual(values, want) {
				t.Fatalf("%s branch %d: got %v, %v", dialect, i, values, err)
			}
		}
	}
}
