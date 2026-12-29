package orm

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type planQuery struct{ Bound[int, int, planQuery] }

// TestPreparedQueryDefaults keeps both constructors aligned as query options evolve.
func TestPreparedQueryDefaults(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "value"}}
	start := m.PrepareQuery[int, planQuery](nil)
	pool := sql.OpenDB(batchConnector{conn: &readProbe{}})
	defer pool.Close()
	first := Open(pool, Config{Dialect: Postgres})
	second := Open(pool, Config{Dialect: MySQL}).Shard("east").Primary().WithoutAutomaticStatementReuse()
	plans := start(first).plans
	for _, session := range []DB{first, second, first} {
		got := start(session)
		want := m.Query(session)
		if got.db != session || got.model != &m || got.plans != plans || plans == nil || plans.shared || plans == want.plans {
			t.Fatal("generated query lost its session, model or private plans")
		}
		want.plans = plans
		if !reflect.DeepEqual(got.Query, want) {
			t.Fatal("generated query differs from handwritten defaults")
		}
		branch := got.WhereID(7).Limit(1)
		if branch.db != session || branch.plans != plans || !branch.filtered() || got.filtered() || got.limit != -1 {
			t.Fatal("branch changed the original query or lost its binding")
		}
	}
}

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
		text, err := q.singleInsert("items", true)
		if err != nil || text != `INSERT INTO "items" ("a","b") VALUES ($1,$2) RETURNING "id"` {
			t.Fatal(text, err)
		}
	}
	if q.plans.insert.Load() == nil {
		t.Fatal("missing insert SQL")
	}
	m.Keys = []string{"alternate"}
	if text, err := q.singleInsert("items", true); err != nil || !strings.HasSuffix(text, ` RETURNING "alternate"`) {
		t.Fatal(text, err)
	}
	m.Keys = nil
	if text, err := q.singleInsert("other", true); err != nil || !strings.HasPrefix(text, `INSERT INTO "other" `) {
		t.Fatal(text, err)
	}
	m.InsertColumns = []string{"a"}
	text, err := q.singleInsert("items", false)
	if err != nil || text != `INSERT INTO "items" ("a") VALUES ($1)` {
		t.Fatal(text, err)
	}
	q = m.PrepareQuery[int, planQuery](nil)(q.db)
	if _, err := q.singleInsert("items", false); err != nil {
		t.Fatal(err)
	}
	m.Keys = []string{"id", "b"}
	if _, err := q.singleInsert("items", true); err == nil {
		t.Fatal("ambiguous key")
	}
}

// TestInsertPlanDialects keeps quoting and generated keys specific to each session.
func TestInsertPlanDialects(t *testing.T) {
	m := insertReuseModel()
	start := m.PrepareQuery[int64, insertPlanQuery](nil)
	for _, test := range []struct {
		dialect            Dialect
		ordinary, defaults string
	}{
		{Postgres, `INSERT INTO "order" ("value") VALUES ($1) RETURNING "id"`, `INSERT INTO "order" DEFAULT VALUES RETURNING "id"`},
		{MySQL, "INSERT INTO `order` (`value`) VALUES (?)", "INSERT INTO `order` () VALUES ()"},
		{SQLite, `INSERT INTO "order" ("value") VALUES (?) RETURNING "id"`, `INSERT INTO "order" DEFAULT VALUES RETURNING "id"`},
	} {
		q := start(DB{cfg: &Config{Dialect: test.dialect}})
		for _, defaults := range []bool{false, false, true, false} {
			want := test.ordinary
			m.InsertColumns = nil
			if defaults {
				want = test.defaults
				m.InsertColumns = []string{}
			}
			if got, err := q.singleInsert("order", test.dialect != MySQL); err != nil || got != want {
				t.Fatal(test.dialect, got, err)
			}
		}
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
			q := start(d).WhereID(i).Limit(1).Query
			text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
			if err != nil || !strings.HasSuffix(text, " = "+d.param(1)+" LIMIT 1") || len(args) != 1 || args[0] != i {
				t.Error(text, args, err)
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
