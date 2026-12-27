package orm

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"
)

// borrowedMultiChange retains caller storage across repeated multi-column writes.
type borrowedMultiChange struct {
	columns []string
	values  []any
}

// Assignments exposes spare capacity so accidental filter appends remain observable.
func (c borrowedMultiChange) Assignments(*int) ([]string, []any) {
	return c.columns, c.values[:len(c.columns)]
}

// TestMultiChangePrivateBindings checks that each internal binding owns its filter slot.
func TestMultiChangePrivateBindings(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	fields := Changes(BindColumn[int, int](&m, 1).Set(2), BindColumn[int, int](&m, 2).Set(3))
	cols, args, err := assignments(fields, 1)
	if err != nil || len(args) != 2 || cap(args) != 3 || changeBindingFor(fields) != ownedBindings {
		t.Fatal(cols, args, err)
	}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	if err := changeTable(t.Context(), q, &Event{}, "items", "update", cols, args, changeBindingFor(fields)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(args[:cap(args)], []any{2, 3, 7}) {
		t.Fatal("private bindings were not reused", args[:cap(args)])
	}
	cols[0], args[0] = "other", nil
	nextCols, nextArgs, err := assignments(fields, 1)
	if err != nil || nextCols[0] != "a" {
		t.Fatal(nextCols, nextArgs, err)
	}
	if ref, ok := nextArgs[0].(assignmentRef[int]); !ok || ref.value != 2 {
		t.Fatal("reused change lost its captured assignment", nextArgs)
	}
	if _, _, err := assignments(Changes[int](), 1); err == nil {
		t.Fatal("empty internal change accepted")
	}
}

// TestMultiChangeReuse keeps increments and replacement values intact across public writes.
func TestMultiChangeReuse(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}, Bind: func(row *int, dest []any) {
		for i := range dest {
			dest[i] = row
		}
	}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	a, b := BindNumberColumn[int, int](&m, 1), BindNumberColumn[int, int](&m, 2)
	for _, change := range []Change[int]{Changes(a.Set(2), b.Set(3)), a.Set(2).And(b.Add(3))} {
		for _, id := range []int{7, 9, 7} {
			if n, err := start(d).WhereID(id).Update(t.Context(), change); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if err := start(d).UpdateOne(t.Context(), id, change); err != nil {
				t.Fatal(err)
			}
			want := `UPDATE "items" SET "a"=$1,"b"=$2 WHERE "id" = $3`
			if _, ok := change.(changes[int])[1].value.(increment); ok {
				want = `UPDATE "items" SET "a"=$1,"b"="b"+$2 WHERE "id" = $3`
			}
			if conn.query != want || len(conn.args) != 3 || conn.args[0].Value != int64(2) || conn.args[1].Value != int64(3) || conn.args[2].Value != int64(id) {
				t.Fatal(conn.query, conn.args)
			}
			if n, err := start(d).WhereID(id).Where("id <> ?", 0).Update(t.Context(), change); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if len(conn.args) != 4 || conn.args[0].Value != int64(2) || conn.args[1].Value != int64(3) || conn.args[2].Value != int64(id) || conn.args[3].Value != int64(0) {
				t.Fatal("additional filters exceeded reserved capacity", conn.args)
			}
		}
	}
}

// TestMultiChangeCodecRetry preserves captured inputs after partial encoding and provider failure.
func TestMultiChangeCodecRetry(t *testing.T) {
	failure := errors.New("codec failed")
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}, Storage: map[string]FieldStorage{
		"b": FieldStorage{Binary: true}.Codec(bytesCodec{err: failure}),
	}}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	change := Changes(BindColumn[int, int](&m, 1).Set(2), BindColumn[int, []byte](&m, 2).Set([]byte("payload")))
	for range 2 {
		if _, err := q.Update(t.Context(), change); !errors.Is(err, failure) || conn.query != "" {
			t.Fatal("failed encoding reached driver", conn.query, err)
		}
	}
	m.Storage["b"] = FieldStorage{Binary: true}.Codec(bytesCodec{})
	for range 2 {
		if n, err := q.Update(t.Context(), change); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if len(conn.args) != 3 || conn.args[0].Value != int64(2) || string(conn.args[1].Value.([]byte)) != "payload" || conn.args[2].Value != int64(7) {
			t.Fatal(conn.args)
		}
	}
}

// compoundChangeQuery exercises the same update path as generated compound keys.
type compoundChangeQuery struct {
	Bound[int, [2]int, compoundChangeQuery]
}

// TestMultiChangeFilters counts actual operands across a prefix, a set and a two-part key.
func TestMultiChangeFilters(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"tenant", "id", "a", "b"}, Keys: []string{"tenant", "id"}}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	start := m.PrepareQuery[[2]int, compoundChangeQuery](func(key [2]int) []any { return []any{key[0], key[1]} })
	q := start(Open(pool, Config{Dialect: Postgres})).Where("id IN ?", []int{3, 7, 9})
	for i := range 5 {
		q = q.Where("id <> ?", i+20)
	}
	if q.prefix == nil || q.filterBindings() != 8 {
		t.Fatal(q.prefix, q.filterBindings())
	}
	change := Changes(BindColumn[int, int](&m, 2).Set(42), BindColumn[int, int](&m, 3).Set(24))
	if err := q.UpdateOne(t.Context(), [2]int{1, 7}, change); err != nil {
		t.Fatal(err)
	}
	want := []int64{42, 24, 3, 7, 9, 20, 21, 22, 23, 24, 1, 7}
	if len(conn.args) != len(want) {
		t.Fatal(conn.args)
	}
	for i, value := range want {
		if conn.args[i].Value != value {
			t.Fatal(i, conn.args, want)
		}
	}
	group := start(q.db).WhereIDs([][2]int{{1, 2}, {3, 4}})
	for range 2 {
		if n, err := group.Update(t.Context(), change); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if len(conn.args) != 6 || conn.args[0].Value != int64(42) || conn.args[5].Value != int64(4) {
			t.Fatal(conn.args)
		}
	}
}

// TestMultiChangeBorrowedBindings protects both transformed arguments and caller spare capacity.
func TestMultiChangeBorrowedBindings(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7).Where("id <> ?", 9)
	for _, values := range [][]any{
		{2, 3, "spare", "also spare"},
		{BindColumn[int, int](&m, 1).Set(2), BindColumn[int, int](&m, 2).Set(3), "spare", "also spare"},
	} {
		original := slices.Clone(values)
		change := borrowedMultiChange{[]string{"a", "b"}, values}
		if changeBindingFor[int](change) != borrowedBindings {
			t.Fatal("custom change claimed owned storage")
		}
		for range 2 {
			if n, err := q.Update(t.Context(), change); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if !reflect.DeepEqual(values, original) || !reflect.DeepEqual(change.columns, []string{"a", "b"}) {
				t.Fatal("custom bindings mutated", change)
			}
			if len(conn.args) != 4 || conn.args[0].Value != int64(2) || conn.args[1].Value != int64(3) || conn.args[2].Value != int64(7) || conn.args[3].Value != int64(9) {
				t.Fatal(conn.args)
			}
		}
	}
}

// BenchmarkMultiFieldChanges compares fresh single and multiple assignments with reusable captures.
func BenchmarkMultiFieldChanges(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b", "c"}}
	a, c, e := BindColumn[int, int](&m, 1), BindColumn[int, int](&m, 2), BindColumn[int, int](&m, 3)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	q := m.Query(Open(pool, Config{Dialect: Postgres})).Where("id = ?", 7)
	reused := Changes(a.Set(2), c.Set(3), e.Set(4))
	for _, name := range []string{"one", "multiple", "reused", "scoped"} {
		b.Run(name, func(b *testing.B) {
			query := q
			if name == "scoped" {
				query = q.Where("id <> ?", 9)
			}
			b.ReportAllocs()
			for b.Loop() {
				change := reused
				switch name {
				case "one":
					change = a.Set(2)
				case "multiple":
					change = Changes(a.Set(2), c.Set(3), e.Set(4))
				}
				if _, err := query.Update(b.Context(), change); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
