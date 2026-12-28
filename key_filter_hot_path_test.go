package orm

import (
	"database/sql"
	"reflect"
	"testing"
)

// TestSecondValueFilterSnapshots protects the new capture buffer and both sibling queries.
func TestSecondValueFilterSnapshots(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "name", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	base := start(d).WhereID(7)
	first, second := []byte("first"), []byte("second")
	left := base.Where("name = ?", first)
	right := base.Where("name = ?", second)
	first[0], second[0] = 'X', 'Y'
	long := left.Where("a = ?", 3).Where("b = ?", 4).Where("id <> ?", 8)
	for _, test := range []struct {
		query Query[int]
		want  []any
	}{
		{base.Query, []any{7}},
		{left.Query, []any{7, []byte("first")}},
		{right.Query, []any{7, []byte("second")}},
		{long.Query, []any{7, []byte("first"), 3, 4, 8}},
		{left.Query, []any{7, []byte("first")}},
		{base.Query, []any{7}},
	} {
		_, values, err := selectFields(t.Context(), test.query, d, "", false, m.Columns, nil)
		if err != nil || !reflect.DeepEqual(values, test.want) {
			t.Fatal(values, test.want, err)
		}
	}
}

// BenchmarkKeyFilterCapture isolates scalar predicate capture from database conversion.
func BenchmarkKeyFilterCapture(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	b.Run("single", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			q := start(d).WhereID(1024)
			if !q.filtered() || q.filterBindings() != 1 {
				b.Fatal(q.err)
			}
		}
	})
	b.Run("scoped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			q := start(d).WhereID(1024).Where("a = ?", 2)
			if len(q.filters) != 2 {
				b.Fatal(q.err)
			}
		}
	})
}

// BenchmarkScopedKeyChanges measures the second scalar comparison in complete writes.
func BenchmarkScopedKeyChanges(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	value := BindColumn[int, int](&m, 2)
	b.Run("update", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := start(d).WhereID(1024).Where("a = ?", 2).Update(b.Context(), value.Set(3)); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("delete", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := start(d).WhereID(1024).Where("a = ?", 2).Delete(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
