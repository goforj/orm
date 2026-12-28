package orm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// TestOrderedReadPlan compares current bindings and every mutable SQL component with compilation.
func TestOrderedReadPlan(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b", "deleted"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: Postgres}}
	base := start(d).Where("a > ?", 1).Where("b IN ?", 2, 3).OrderByDesc("b").OrderBy("id").Limit(8).Offset(2).Query
	check := func(q Query[int], cols []string) {
		t.Helper()
		text, args, err := selectFields(t.Context(), q, q.db, "", false, cols, nil)
		q.plans = nil
		want, values, failure := selectFields(t.Context(), q, q.db, "", false, cols, nil)
		if text != want || !reflect.DeepEqual(args, values) || !errorsEqual(err, failure) {
			t.Fatalf("%s %v %v versus %s %v %v", text, args, err, want, values, failure)
		}
	}
	check(base, m.Columns)
	plan := base.plans.read.Load()
	if plan == nil {
		t.Fatal("missing ordered read plan")
	}
	hot := start(d).Where("a > ?", 99).Where("b IN ?", 100, 101).OrderByDesc("b").OrderBy("id").Limit(8).Offset(2).Query
	check(hot, m.Columns)
	_, args, err := selectFields(t.Context(), hot, d, "", false, m.Columns, nil)
	if err != nil || !reflect.DeepEqual(args, []any{99, 100, 101}) {
		t.Fatal(args, err)
	}
	args[0] = "caller mutation"
	_, next, err := selectFields(t.Context(), hot, d, "", false, m.Columns, nil)
	if err != nil || next[0] != 99 || hot.filters[0].args[0] != 99 {
		t.Fatal("execution arguments alias query storage", next, err)
	}
	for _, change := range []func(Query[int]) Query[int]{
		func(q Query[int]) Query[int] { q.limit++; return q },
		func(q Query[int]) Query[int] { q.offset++; return q },
		func(q Query[int]) Query[int] { q.order = "a"; return q },
		func(q Query[int]) Query[int] { q.distinct = true; return q },
		func(q Query[int]) Query[int] { q.filters = []predicate{q.filters[1], q.filters[0]}; return q },
		func(q Query[int]) Query[int] {
			q.filters = append([]predicate(nil), q.filters...)
			q.filters[0].op = "< ?"
			return q
		},
		func(q Query[int]) Query[int] {
			q.filters = append([]predicate(nil), q.filters...)
			q.filters[0].column = "id"
			return q
		},
		func(q Query[int]) Query[int] {
			q.filters = append([]predicate(nil), q.filters...)
			q.filters[1].args = []any{4}
			return q
		},
		func(q Query[int]) Query[int] { return q.Where("deleted IS NULL") },
		func(q Query[int]) Query[int] { q.db.cfg = &Config{Dialect: SQLite}; return q },
		func(q Query[int]) Query[int] { q.db.cfg = &Config{Dialect: MySQL}; return q },
		func(q Query[int]) Query[int] {
			q.db.cfg = &Config{Dialect: Postgres, Table: func(string, string) (string, error) { return "tenant_items", nil }}
			return q
		},
	} {
		check(change(hot), m.Columns)
	}
	check(hot, []string{"b", "id"})
	check(hot, []string{"invalid!"})
	m.Columns[2] = "renamed"
	check(hot, m.Columns)
	if plan.columns[2] != "b" || hot.plans.read.Load() != plan {
		t.Fatal("plan changed after publication", plan)
	}
}

// TestOrderedReadPlanPolicies applies visibility on each execution before reusing SQL.
func TestOrderedReadPlanPolicies(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "tenant", "deleted"}, Deleted: "deleted"}
	start := m.PrepareQuery[int, planQuery](nil)
	tenant := 1
	column := "tenant"
	failure := errors.New("policy denied")
	denied := false
	d := DB{cfg: &Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) {
		if denied {
			return nil, failure
		}
		return []Constraint{{column, tenant}}, nil
	}}}
	for _, deleted := range []bool{false, true} {
		for _, value := range []int{1, 23} {
			tenant = value
			q := start(d).OrderBy("id").Limit(5).Query
			q.deletedOnly = deleted
			q, err := secureQuery(t.Context(), q, d, false)
			if err != nil {
				t.Fatal(err)
			}
			text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
			q.plans = nil
			want, values, failure := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
			if text != want || !reflect.DeepEqual(args, values) || !errorsEqual(err, failure) || args[0] != int64(value) {
				t.Fatal(text, args, err, want, values, failure)
			}
		}
	}
	column = "id"
	q, err := secureQuery(t.Context(), start(d).OrderBy("id").Limit(5).Query, d, false)
	if err != nil {
		t.Fatal(err)
	}
	text, _, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
	if err != nil || !strings.Contains(text, `WHERE "id" = $1`) {
		t.Fatal(text, err)
	}
	denied = true
	if _, err := secureQuery(t.Context(), q, d, false); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

// TestOrderedReadPlanBounds rejects oversized shapes and preserves parameter-budget errors.
func TestOrderedReadPlanBounds(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	start := m.PrepareQuery[int, planQuery](nil)
	d := DB{cfg: &Config{Dialect: SQLite}}
	base := start(d).Where("a > ?", 1).OrderBy("id").Limit(5).Query
	if _, _, err := selectFields(t.Context(), base, d, "", false, m.Columns, nil); err != nil {
		t.Fatal(err)
	}
	plan := base.plans.read.Load()
	if plan == nil {
		t.Fatal("missing plan")
	}
	tooMany := base
	tooMany.filters = []predicate{{column: "a", op: "IN ?", args: make([]any, d.budget()+1)}}
	if _, _, err := selectFields(t.Context(), tooMany, d, "", false, m.Columns, nil); err == nil || err.Error() != "query exceeds dialect parameter budget" {
		t.Fatal(err)
	}
	wide := base
	wide.plans = new(modelSQL)
	if _, _, err := selectFields(t.Context(), wide, d, "", false, []string{strings.Repeat("a", 4096)}, nil); err != nil {
		t.Fatal(err)
	}
	if wide.plans.read.Load() != nil {
		t.Fatal("oversized SQL retained")
	}
	compiled := base
	compiled.filters = []predicate{{column: "a", op: "> ?", args: []any{42}, compile: func(context.Context, DB, *strings.Builder, []any) ([]any, error) { return nil, errors.New("compiled") }}}
	if _, _, err := selectFields(t.Context(), compiled, d, "", false, m.Columns, nil); err == nil || err.Error() != "compiled" {
		t.Fatal(err)
	}
	compiled.plans = new(modelSQL)
	compiled.filters[0].compile = func(_ context.Context, _ DB, b *strings.Builder, args []any) ([]any, error) {
		b.WriteString("1=1")
		return args, nil
	}
	for _, q := range []Query[int]{
		compiled,
		base.Where("a = ?", 2).Where("a = ?", 3).Where("a = ?", 4).Where("a = ?", 5),
		base.Where("a IN ?", []int{}),
	} {
		q.plans = new(modelSQL)
		if _, _, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil); err != nil || q.plans.read.Load() != nil {
			t.Fatal("unsupported context admitted", err)
		}
	}
	if base.plans.read.Load() != plan {
		t.Fatal("bounded slot replaced")
	}
}

// TestConcurrentOrderedReadPlan verifies competing publication and independent hot arguments.
func TestConcurrentOrderedReadPlan(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	start := m.PrepareQuery[int, planQuery](nil)
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			d := DB{cfg: &Config{Dialect: []Dialect{SQLite, MySQL, Postgres}[i%3]}}
			for range 20 {
				q := start(d).Where("a > ?", i).OrderBy("id").Limit(7).Offset(2).Query
				text, args, err := selectFields(t.Context(), q, d, "", false, m.Columns, nil)
				if err != nil || len(args) != 1 || args[0] != i || !strings.Contains(text, " > "+d.param(1)) {
					t.Error(text, args, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// BenchmarkOrderedReadPlan isolates SQL construction from dispatch and database latency.
func BenchmarkOrderedReadPlan(b *testing.B) {
	for _, cached := range []bool{false, true} {
		name := "compile"
		if cached {
			name = "plan"
		}
		b.Run(name, func(b *testing.B) {
			m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
			start := m.PrepareQuery[int, planQuery](nil)
			d := DB{cfg: &Config{Dialect: Postgres}}
			b.ReportAllocs()
			for value := 0; b.Loop(); value++ {
				q := start(d).Where("a > ?", value).Where("b = ?", value+1).OrderByDesc("b").OrderBy("id").Limit(25).Offset(5).Query
				if !cached {
					q.plans = nil
				}
				if _, _, err := selectFields(b.Context(), q, d, "", false, m.Columns, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
