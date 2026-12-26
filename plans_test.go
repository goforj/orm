package orm

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type planQuery struct{ Bound[int, int, planQuery] }

// TestReadPlans compares repeated lookups with the ordinary compiler across sessions.
func TestReadPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	base := start(d).WhereID(1).Limit(1).Query
	check := func(q Query[int], cols []string, aggregate bool) {
		t.Helper()
		projection := ""
		if aggregate {
			projection = "COUNT(*)"
			cols = nil
		}
		text, args, err := selectFields(t.Context(), q, q.db, projection, aggregate, cols, nil)
		q.plans = nil
		want, bindings, failure := selectFields(t.Context(), q, q.db, projection, aggregate, cols, nil)
		if text != want || !reflect.DeepEqual(args, bindings) || !errorsEqual(err, failure) {
			t.Fatalf("%s %v %v vs %s %v %v", text, args, err, want, bindings, failure)
		}
	}
	for _, count := range []bool{false, true} {
		check(base, m.Columns, count)
		check(start(d).WhereID(23).Limit(1).Query, m.Columns, count)
		check(base, []string{"a", "id"}, count)
		check(base, []string{"invalid!"}, count)
		check(base.Where("b = ?", 2), m.Columns, count)
		check(start(d).Where("a = ?", 2).Limit(1).Query, m.Columns, count)
		check(start(d).Where("id > ?", 2).Limit(1).Query, m.Columns, count)
		check(base.Limit(2), m.Columns, count)
		check(base.OrderBy("a"), m.Columns, count)
		for _, cfg := range []Config{{Dialect: MySQL}, {Dialect: SQLite}, {Dialect: Postgres, Table: func(string, string) (string, error) { return "tenant_items", nil }}} {
			check(start(DB{cfg: &cfg}).WhereID(42).Limit(1).Query, m.Columns, count)
		}
	}
	if base.plans.lookup.Load() == nil || base.plans.count.Load() == nil {
		t.Fatal("missing SQL")
	}
	changed := base
	changed.distinct = true
	check(changed, m.Columns, false)
	changed = base
	changed.lock = true
	check(changed, m.Columns, false)
	changed = base
	changed.offset = 5
	check(changed, m.Columns, false)
	wide := start(d).WhereID(5).Limit(1).Query
	wide.plans = new(modelSQL)
	check(wide, []string{strings.Repeat("a", 4096)}, false)
	if wide.plans.lookup.Load() != nil {
		t.Fatal("oversized plan retained")
	}
	m.Columns[2] = "renamed"
	check(base, m.Columns, false)
}

// TestWritePlans verifies current parameters, visibility and model ownership on a hot path.
func TestWritePlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	m.Bind = func(row *int, dest []any) { dest[1] = row }
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	col := BindColumn[int, int](&m, 1)
	for _, id := range []int{1, 42} {
		q := start(d).WhereID(id)
		if n, err := q.Update(t.Context(), col.Set(id+1)); err != nil || n != 1 || conn.query != `UPDATE "items" SET "a"=$1 WHERE "id" = $2` || len(conn.args) != 2 || conn.args[0].Value != int64(id+1) || conn.args[1].Value != int64(id) {
			t.Fatal(n, err, conn.query, conn.args)
		}
		if n, err := q.Delete(t.Context()); err != nil || n != 1 || conn.query != `DELETE FROM "items" WHERE "id" = $1` || len(conn.args) != 1 || conn.args[0].Value != int64(id) {
			t.Fatal(n, err, conn.query, conn.args)
		}
	}
	q := start(d).WhereID(3)
	if q.plans.update.Load() == nil || q.plans.remove.Load() == nil {
		t.Fatal("missing write SQL")
	}
	other := m
	if _, err := q.Update(t.Context(), BindColumn[int, int](&other, 1).Set(4)); !errors.Is(err, errColumn) {
		t.Fatal(err)
	}
	if _, err := q.Update(t.Context(), Assignment[int]{&m, "a", increment{1}}); err != nil || !strings.Contains(conn.query, `"a"="a"+$1`) {
		t.Fatal(conn.query)
	}
	scoped := Open(pool, Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) { return []Constraint{{"b", 7}}, nil }})
	if _, err := start(scoped).WhereID(4).Update(t.Context(), col.Set(9)); err != nil || !strings.HasSuffix(conn.query, `AND "b" = $3`) || len(conn.args) != 3 || conn.args[2].Value != int64(7) {
		t.Fatal(err, conn.query, conn.args)
	}
	if _, err := start(scoped).WhereID(5).Delete(t.Context()); err != nil || !strings.HasSuffix(conn.query, `AND "b" = $2`) || len(conn.args) != 2 || conn.args[1].Value != int64(7) {
		t.Fatal(err, conn.query, conn.args)
	}
	mapped := Open(pool, Config{Dialect: Postgres, Table: func(shard, table string) (string, error) { return shard + "_" + table, nil }})
	if _, err := start(mapped.Shard("east")).WhereID(5).Update(t.Context(), col.Set(8)); err != nil || !strings.HasPrefix(conn.query, `UPDATE "east_items" `) {
		t.Fatal(err, conn.query)
	}
	m.Storage = map[string]FieldStorage{"a": {}}
	if slot, _ := q.changeSlot("update", []string{"a"}, []any{col.Set(5)}); slot != nil {
		t.Fatal("storage codec bypassed")
	}
	m.Storage = nil
	m.InsertColumns = []string{"b"}
	if _, err := q.Update(t.Context(), col.Set(9)); err == nil {
		t.Fatal("cached assignment to read-only column")
	}
}

// TestInsertPlans preserves returning columns and omitted defaults across calls.
func TestInsertPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	q := start(DB{cfg: &Config{Dialect: Postgres}})
	for range 2 {
		text, err := q.singleInsert(`"items"`, true)
		if err != nil || text != `INSERT INTO "items" ("a","b") VALUES ($1,$2) RETURNING "id"` {
			t.Fatal(text, err)
		}
	}
	if q.plans.insert.Load() == nil {
		t.Fatal("missing insert SQL")
	}
	m.Keys = []string{"alternate"}
	if text, err := q.singleInsert(`"items"`, true); err != nil || !strings.HasSuffix(text, ` RETURNING "alternate"`) {
		t.Fatal(text, err)
	}
	m.Keys = nil
	if text, err := q.singleInsert(`"other"`, true); err != nil || !strings.HasPrefix(text, `INSERT INTO "other" `) {
		t.Fatal(text, err)
	}
	m.InsertColumns = []string{"a"}
	text, err := q.singleInsert(`"items"`, false)
	if err != nil || text != `INSERT INTO "items" ("a") VALUES ($1)` {
		t.Fatal(text, err)
	}
	q = m.PrepareQuery[int, planQuery](nil)(q.db)
	if _, err := q.singleInsert(`"items"`, false); err != nil {
		t.Fatal(err)
	}
	m.Keys = []string{"id", "b"}
	if _, err := q.singleInsert(`"items"`, true); err == nil {
		t.Fatal("ambiguous key")
	}
}

// TestWarmChanges checks that a new field or filter cannot reuse the previous binding order.
func TestWarmChanges(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	d := Open(pool, Config{Dialect: Postgres})
	a, b := BindColumn[int, int](&m, 1), BindColumn[int, int](&m, 2)
	if _, err := start(d).WhereID(1).Update(t.Context(), a.Set(2)); err != nil {
		t.Fatal(err)
	}
	if _, err := start(d).WhereID(3).Update(t.Context(), b.Set(4)); err != nil || conn.query != `UPDATE "items" SET "b"=$1 WHERE "id" = $2` {
		t.Fatal(conn.query, err)
	}
	if _, err := start(d).Where("b = ?", 5).Update(t.Context(), a.Set(6)); err != nil || conn.query != `UPDATE "items" SET "a"=$1 WHERE "b" = $2` {
		t.Fatal(conn.query, err)
	}
	if _, err := start(d).WhereID(7).Update(t.Context(), a.Set(8).And(b.Set(9))); err != nil || conn.query != `UPDATE "items" SET "a"=$1,"b"=$2 WHERE "id" = $3` {
		t.Fatal(conn.query, err)
	}
	if len(conn.args) != 3 || conn.args[0].Value != int64(8) || conn.args[1].Value != int64(9) || conn.args[2].Value != int64(7) {
		t.Fatal(conn.args)
	}
}

// TestConcurrentPlans exercises competing first calls without sharing session values.
func TestConcurrentPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	start := m.PrepareQuery[int, planQuery](nil)
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			d := DB{cfg: &Config{Dialect: []Dialect{MySQL, Postgres, SQLite}[i%3]}}
			for _, limit := range []int{1, 20} {
				q := start(d).WhereID(i).Limit(limit).Query
				text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
				if err != nil || !strings.HasSuffix(text, " = "+d.param(1)+" LIMIT "+strconv.Itoa(limit)) || len(args) != 1 || args[0] != i {
					t.Error(text, args, err)
				}
			}
		})
	}
	wg.Wait()
}

// BenchmarkGeneratedDispatch measures PostgreSQL compilation and dispatch without commit latency.
func BenchmarkGeneratedDispatch(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	pool := sql.OpenDB(batchConnector{conn: &writeCaptureConn{}})
	b.Cleanup(func() { pool.Close() })
	d := Open(pool, Config{Dialect: Postgres})
	col := BindColumn[int, int](&m, 1)
	b.Run("update", func(b *testing.B) {
		b.ReportAllocs()
		for id := 1; b.Loop(); id++ {
			if n, err := start(d).WhereID(id).Update(b.Context(), col.Set(id+1)); err != nil || n != 1 {
				b.Fatal(n, err)
			}
		}
	})
	b.Run("lookupSQL", func(b *testing.B) {
		b.ReportAllocs()
		for id := 1; b.Loop(); id++ {
			q := start(d).WhereID(id).Limit(1).Query
			if _, _, err := selectFields(b.Context(), q, d, "", false, m.Columns, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// TestListPlans checks the cached path against the ordinary compiler as bindings and SQL change.
func TestListPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	a, b := BindColumn[int, int](&m, 1), BindColumn[int, int](&m, 2)
	list := func(d DB, n int) Query[int] {
		return start(d).Filter(a.Eq(n), b.Gte(n+1)).Sort(b.Asc()).Limit(30).Query
	}
	check := func(q Query[int], cols []string) {
		t.Helper()
		sql, args, err := selectFields(t.Context(), q, q.db, "", false, cols, nil)
		q.plans = nil
		want, values, failure := selectFields(t.Context(), q, q.db, "", false, cols, nil)
		if sql != want || !reflect.DeepEqual(args, values) || !errorsEqual(err, failure) {
			t.Fatalf("%s %v %v vs %s %v %v", sql, args, err, want, values, failure)
		}
	}
	base := list(d, 1)
	check(base, m.Columns)
	plan := base.plans.list.Load()
	if plan == nil {
		t.Fatal("missing list SQL")
	}
	check(list(d, 17), m.Columns)
	check(base.Limit(2), m.Columns)
	page := base
	page.offset = 7
	check(page, m.Columns)
	check(base.OrderBy("a"), m.Columns)
	check(base.Filter(a.Eq(3)), m.Columns)
	check(base, []string{"b", "a"})
	check(base, []string{"!"})
	check(list(DB{cfg: &Config{Dialect: MySQL}}, 4), m.Columns)
	check(list(DB{cfg: &Config{Dialect: Postgres, Table: func(string, string) (string, error) { return "tenant_items", nil }}}, 9), m.Columns)
	for _, c := range []Condition[int]{a.Ne(2), b.Eq(3), a.In(2, 4), a.IsNull()} {
		check(start(d).Filter(c, b.Gte(4)).Sort(b.Asc()).Limit(30).Query, m.Columns)
	}
	if base.plans.list.Load() != plan {
		t.Fatal("different SQL replaced list plan")
	}
	m.Columns[2] = "renamed"
	check(base, m.Columns)
}

// TestListAdmission keeps callback expressions and variable argument counts out of shared SQL.
func TestListAdmission(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	d := DB{cfg: &Config{Dialect: Postgres}}
	a := BindColumn[int, int](&m, 1)
	start := m.PrepareQuery[int, planQuery](nil)
	for _, c := range []Condition[int]{a.In(1), a.Between(1, 2), a.IsNull()} {
		q := start(d).Filter(c).Query
		if _, _, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil); err != nil || q.plans.list.Load() != nil {
			t.Fatal(c, err)
		}
	}
	q := start(d).Filter(a.Lt(7)).Query
	if _, _, err := selectFields(t.Context(), q, d, "", false, []string{strings.Repeat("x", 4096)}, nil); err != nil || q.plans.list.Load() != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4, 6} {
		q = start(d).Filter(a.Lt(n)).Query
		text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
		if err != nil || q.plans.list.Load() == nil || len(args) != 1 || args[0] != n || cap(args) != 1 {
			t.Fatal(text, args, err)
		}
	}
}

// TestListCallback ensures a custom compiler always runs, even with matching metadata.
func TestListCallback(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	d := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	for _, warm := range []bool{false, true} {
		q := start(d).Where("a > ?", 42).Query
		if warm {
			if _, _, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil); err != nil {
				t.Fatal(err)
			}
		}
		failure := errors.New("custom compiler")
		q.filters[0].compile = func(context.Context, DB, *strings.Builder, []any) ([]any, error) { return nil, failure }
		if _, _, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil); err != failure {
			t.Fatal(err)
		}
	}
}

// TestScalarBindings checks built-in arguments alongside mutable data and a named string codec.
func TestScalarBindings(t *testing.T) {
	values := []any{nil, int(1), int8(2), int16(3), int32(4), int64(5), uint(6), uint8(7), uint16(8), uint32(9), uint64(10), float32(11), float64(12), "key", true}
	data := []byte("value")
	args := predicateArgs(append(slices.Clone(values), data, roundTripKey("id")))
	data[0] = 'X'
	if !reflect.DeepEqual(args[:len(values)], values) || string(args[len(values)].([]byte)) != "value" {
		t.Fatal(args)
	}
	key, ok := args[len(values)+1].(*roundTripKey)
	if !ok || *key != "id" {
		t.Fatal(args)
	}
}
