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

// TestFilteredWritePlans compares cold and warm writes with the ordinary compiler.
func TestFilteredWritePlans(t *testing.T) {
	for _, dialect := range []Dialect{Postgres, MySQL, SQLite} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			c := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: c})
			defer pool.Close()
			d := Open(pool, Config{Dialect: dialect, Table: func(shard, table string) (string, error) { return shard + table, nil }}).WithoutAutomaticStatementReuse()
			m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
			id := BindNumberColumn[int, int](&m, 0)
			a, b := BindColumn[int, int](&m, 1), BindColumn[int, int](&m, 2)
			base := m.Query(d)
			check := func(q Query[int], change Change[int]) {
				t.Helper()
				run := func(q Query[int]) error {
					if change == nil {
						_, err := q.Delete(ctx)
						return err
					}
					_, err := q.Update(ctx, change)
					return err
				}
				if err := run(q); err != nil {
					t.Fatal(err)
				}
				text, args := c.query, c.args
				q.plans = nil
				if err := run(q); err != nil || text != c.query || !reflect.DeepEqual(args, c.args) {
					t.Fatal(text, args, c.query, c.args, err)
				}
			}
			for _, num := range []int{2, 7, 11} {
				q := base.Filter(id.Gte(num), id.Lte(num+2))
				check(q, a.Set(num).And(b.Set(num+1)))
				check(q, nil)
			}
			update, remove := base.plans.filteredUpdate.Load(), base.plans.filteredDelete.Load()
			if update == nil || remove == nil || update.arguments != 4 || remove.arguments != 2 || !strings.HasPrefix(update.text, "UPDATE ") || !strings.HasPrefix(remove.text, "DELETE FROM ") {
				t.Fatal(update, remove)
			}
			for _, q := range []Query[int]{
				base.Filter(id.Lte(9), id.Gte(4)),
				base.Filter(id.Gte(1), id.Lt(3)),
				base.Filter(id.In(2, 5, 9)),
				base.Filter(id.In()),
				m.Query(d.Shard("east_")).Filter(id.Gte(2), id.Lte(5)),
			} {
				check(q, a.Set(77).And(b.Set(78)))
				check(q, nil)
			}
			q := base.Filter(id.Gte(1), id.Lte(6))
			check(q, b.Set(9).And(a.Set(8)))
			check(q, borrowedMultiChange{columns: []string{"a", "b"}, values: []any{9, 8, 7, 6}})
			for i := range 20 {
				q = q.Where("b > ?", i)
			}
			check(q, a.Set(90).And(b.Set(91)))
			check(q, nil)
			if update != base.plans.filteredUpdate.Load() || remove != base.plans.filteredDelete.Load() {
				t.Fatal("a different shape replaced a warm template")
			}
		})
	}
}

// TestFilteredWriteValidation changes the authorization and field semantics under a matching SQL shape.
func TestFilteredWriteValidation(t *testing.T) {
	ctx := t.Context()
	c := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: c})
	defer pool.Close()
	var policy []Constraint
	d := Open(pool, Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) { return policy, nil }})
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}, Bind: func(r *int, dest []any) { dest[1] = r }}
	a := BindNumberColumn[int, int](&m, 1)
	base := m.Query(d).Where("id > ?", 1)
	q := base.Where("a = ?", 2)
	for _, n := range []int{3, 7} {
		if _, err := q.Update(ctx, a.Set(n)); err != nil || c.query != `UPDATE "items" SET "a"=$1 WHERE "id" > $2 AND "a" = $3` || c.args[0].Value != int64(n) {
			t.Fatal(c.query, c.args, err)
		}
	}
	if q.plans.filteredUpdate.Load() == nil {
		t.Fatal("missing update template")
	}
	if _, err := q.Update(ctx, a.Add(1)); err != nil || !strings.Contains(c.query, `"a"="a"+$1`) {
		t.Fatal(c.query, err)
	}
	reject := func(q Query[int], change Change[int]) {
		t.Helper()
		c.query = ""
		if _, err := q.Update(ctx, change); err == nil || c.query != "" {
			t.Fatal("invalid update reached execution", err, c.query)
		}
	}
	other := m
	reject(q, BindColumn[int, int](&other, 1).Set(4))
	reject(q, Assignment[int]{&m, "id", 9})
	reject(q.Limit(1), a.Set(9))
	policy = []Constraint{{Column: "a", Value: 7}}
	reject(base, a.Set(9))
	policy = nil
	m.InsertColumns = []string{"b"}
	reject(q, a.Set(9))
	m.InsertColumns = nil
	m.Storage = map[string]FieldStorage{"a": {}}
	reject(q, a.Set(9))
	m.Storage = map[string]FieldStorage{"a": FieldStorage{Text: true}.JSON()}
	if _, err := q.Update(ctx, a.Set(9)); err != nil || c.args[0].Value != "9" {
		t.Fatal("storage encoding was skipped", c.args, err)
	}
	m.Storage = nil
	c.query = ""
	failure := errors.New("compiled filter")
	q.filters[0].compile = func(context.Context, DB, *strings.Builder, []any) ([]any, error) { return nil, failure }
	if _, err := q.Update(ctx, a.Set(9)); !errors.Is(err, failure) || c.query != "" {
		t.Fatal(c.query, err)
	}
}

// TestFilteredWriteBudget counts the replacement before deciding whether an IN list fits.
func TestFilteredWriteBudget(t *testing.T) {
	c := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: c})
	defer pool.Close()
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	id, a := BindColumn[int, int](&m, 0), BindColumn[int, int](&m, 1)
	q := m.Query(Open(pool, Config{Dialect: SQLite}))
	ids := make([]int, 999)
	for i, n := range []int{999, 998, 998, 999} {
		ids[0] = i
		c.query = ""
		_, err := q.Filter(id.In(ids[:n]...)).Update(t.Context(), a.Set(i))
		if n == 999 {
			if err == nil || c.query != "" || i == 0 && q.plans.filteredUpdate.Load() != nil {
				t.Fatal(i, err, c.query)
			}
		} else if err != nil || len(c.args) != 999 || c.args[1].Value != int64(i) || q.plans.filteredUpdate.Load() == nil {
			t.Fatal(i, err, len(c.args))
		}
	}
}

// TestConcurrentFilteredWrites keeps per-call bindings independent during competing publication.
func TestConcurrentFilteredWrites(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	start := m.PrepareQuery[int, planQuery](nil)
	id, a := BindNumberColumn[int, int](&m, 0), BindColumn[int, int](&m, 1)
	var workers sync.WaitGroup
	for i := range 24 {
		workers.Go(func() {
			c := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: c})
			defer pool.Close()
			d := Open(pool, Config{Dialect: Postgres})
			for j := range 6 {
				q := start(d).Filter(id.Gte(i), id.Lte(i+j))
				if _, err := q.Update(t.Context(), a.Set(j)); err != nil || len(c.args) != 3 || c.args[0].Value != int64(j) || c.args[1].Value != int64(i) || c.args[2].Value != int64(i+j) {
					t.Error(c.query, c.args, err)
					return
				}
				if _, err := q.Delete(t.Context()); err != nil || len(c.args) != 2 || c.args[0].Value != int64(i) || c.args[1].Value != int64(i+j) {
					t.Error(c.query, c.args, err)
					return
				}
			}
		})
	}
	workers.Wait()
}

// BenchmarkFilteredWrites isolates repeated bindings from database and commit latency.
func BenchmarkFilteredWrites(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	id := BindNumberColumn[int, int](&m, 0)
	a, other := BindColumn[int, int](&m, 1), BindColumn[int, int](&m, 2)
	for _, op := range []string{"range", "multiple", "delete", "point"} {
		b.Run(op, func(b *testing.B) {
			c := &writeCaptureConn{}
			pool := sql.OpenDB(batchConnector{conn: c})
			defer pool.Close()
			d := Open(pool, Config{Dialect: Postgres})
			ctx := b.Context()
			var i int
			b.ReportAllocs()
			for b.Loop() {
				i = i%99 + 1
				q := m.Query(d)
				var n int64
				var err error
				switch op {
				case "range":
					n, err = q.Filter(id.Gte(1), id.Lte(i)).Update(ctx, a.Set(i))
				case "multiple":
					n, err = q.Filter(id.Gte(1), id.Lte(i)).Update(ctx, a.Set(i).And(other.Set(i)))
				case "delete":
					n, err = q.Filter(id.Gte(1), id.Lte(i)).Delete(ctx)
				case "point":
					n, err = q.Filter(id.Eq(i)).Update(ctx, a.Set(i))
				}
				if err != nil || n != 1 {
					b.Fatal(n, err)
				}
			}
			if len(c.args) == 0 || c.args[len(c.args)-1].Value != int64(i) {
				b.Fatal("incorrect last binding", c.args)
			}
		})
	}
}
