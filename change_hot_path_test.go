package orm

import (
	"database/sql"
	"reflect"
	"testing"
)

// borrowedChange lends the same bindings to every invocation.
type borrowedChange struct {
	columns []string
	values  []any
}

// Assignments models application changes that retain spare binding capacity.
func (c borrowedChange) Assignments(*int) ([]string, []any) { return c.columns, c.values[:1] }

// TestFilteredChangeOwnership keeps application bindings immutable across cold and cached writes.
func TestFilteredChangeOwnership(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	field := BindColumn[int, int](&m, 1).Set(3)
	columns, values := []string{"a"}, []any{field, "spare"}
	change := borrowedChange{columns, values}
	for _, input := range []Change[int]{change, field, change, field} {
		for _, id := range []int{7, 9} {
			if n, err := start(d).WhereID(id).Update(t.Context(), input); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if err := start(d).UpdateOne(t.Context(), id, input); err != nil {
				t.Fatal(err)
			}
			if conn.query != `UPDATE "items" SET "a"=$1 WHERE "id" = $2` || len(conn.args) != 2 || conn.args[0].Value != int64(3) || conn.args[1].Value != int64(id) {
				t.Fatal(conn.query, conn.args)
			}
			if !reflect.DeepEqual(values, []any{field, "spare"}) || columns[0] != "a" {
				t.Fatal(columns, values)
			}
		}
	}
}

// BenchmarkFilteredChanges measures generated query setup and execution together.
func BenchmarkFilteredChanges(b *testing.B) {
	for _, dialect := range []Dialect{Postgres, SQLite} {
		b.Run(string(dialect), func(b *testing.B) {
			m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
			start := m.PrepareQuery[int, planQuery](nil)
			conn := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: conn})
			defer pool.Close()
			d := Open(pool, Config{Dialect: dialect})
			id, value := BindColumn[int, int](&m, 0), BindColumn[int, int](&m, 1)
			b.Run("update", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := start(d).Filter(id.Eq(7)).Update(b.Context(), value.Set(3)); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("delete", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := start(d).Filter(id.Eq(7)).Delete(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
