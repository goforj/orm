package orm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestFilteredCountPlans reuses one generated mapping across different projections,
// parameter counts and sessions. Every result must match the uncached compiler.
func TestFilteredCountPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	start := m.PrepareQuery[int, planQuery](nil)
	id := BindColumn[int, int](&m, 0)
	live := BindColumn[int, bool](&m, 1)
	base := start(DB{cfg: &Config{Dialect: Postgres}}).Query
	check := func(q Query[int], projection string, cols ...string) {
		t.Helper()
		text, args, err := selectFields(t.Context(), q, q.db, projection, projection != "", cols, nil)
		q.plans = nil
		want, values, failure := selectFields(t.Context(), q, q.db, projection, projection != "", cols, nil)
		if text != want || !slices.Equal(args, values) || !errorsEqual(err, failure) {
			t.Fatalf("got %s %v %v, want %s %v %v", text, args, err, want, values, failure)
		}
	}
	for _, q := range []Query[int]{base, base.Filter(live.Eq(true)), base.Filter(IsTrue(live)), base.Filter(IsFalse(live)), base.Filter(id.In()), base.Filter(live.Eq(true).Or(id.Gt(3)))} {
		check(q, "COUNT(*)")
	}
	if base.plans.filteredCount.Load() != nil {
		t.Fatal("an empty filter, a compact plan or a callback took the general count slot")
	}
	cold := base.Filter(live.Eq(true), id.In(1, 3))
	check(cold, "COUNT(*)")
	plan := base.plans.filteredCount.Load()
	if plan == nil || plan.arguments != 3 || base.plans.read.Load() != nil {
		t.Fatal("expected a separate multi-filter count plan")
	}
	hot := base.Filter(live.Eq(false), id.In(4, 5))
	check(hot, "COUNT(*)")
	check(hot, "", m.Columns...)
	check(hot, "COUNT(id)")
	check(hot, "COUNT(DISTINCT id)")
	check(hot, "1")
	if text, _, err := selectSQL(t.Context(), hot, hot.db, "1", false); err != nil || !strings.HasPrefix(text, "SELECT 1 FROM ") {
		t.Fatal(text, err)
	}
	check(hot, "COUNT(*)")
	check(base.Filter(live.Eq(true), id.In(1)), "COUNT(*)")
	check(base.Filter(live.Ne(false), id.In(1, 2)), "COUNT(*)")
	check(base.Filter(id.In(1, 2), live.Eq(false)), "COUNT(*)")
	check(base.Filter(live.Eq(true).And(id.Gt(1))), "COUNT(*)")
	for _, cfg := range []Config{{Dialect: SQLite}, {Dialect: MySQL}, {Dialect: Postgres, Table: func(string, string) (string, error) { return "other_items", nil }}} {
		check(start(DB{cfg: &cfg}).Query.Filter(live.Eq(true), id.In(7, 8)), "COUNT(*)")
	}
	compiled := base.Filter(live.Eq(true), id.In(5, 6))
	refused := errors.New("refused")
	compiled.filters[1].compile = func(context.Context, DB, *strings.Builder, []any) ([]any, error) { return nil, refused }
	if _, _, err := selectSQL(t.Context(), compiled, base.db, "COUNT(*)", true); !errors.Is(err, refused) {
		t.Fatalf("compiled predicate was skipped, err %v", err)
	}
	if base.plans.filteredCount.Load() != plan || base.plans.read.Load() == nil {
		t.Fatal("a later query replaced the count slot or lost the row plan")
	}
}

// TestCountPlanPrefixes checks that an incremental chain matches every filter
// in the shared prefix even when the last condition stays the same.
func TestCountPlanPrefixes(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	start := m.PrepareQuery[int, planQuery](nil)
	db := DB{cfg: &Config{Dialect: Postgres}}
	id := BindColumn[int, int](&m, 0)
	live := BindColumn[int, bool](&m, 1)
	for _, op := range []string{">", ">", "<", ">"} {
		for i := range 3 {
			q := start(db).Where("id "+op+" ?", i).Filter(id.Ne(i + 1)).Filter(id.Ne(i + 2)).Filter(id.Ne(i + 3)).Filter(live.Eq(i == 0)).Query
			if q.prefix == nil {
				t.Fatal("expected a shared filter prefix")
			}
			text, args, err := selectSQL(t.Context(), q, db, "COUNT(*)", true)
			want := `SELECT COUNT(*) FROM "items" WHERE "id" ` + op + ` $1 AND "id" <> $2 AND "id" <> $3 AND "id" <> $4 AND "live" = $5`
			if err != nil || text != want || !slices.Equal(args, []any{i, i + 1, i + 2, i + 3, i == 0}) {
				t.Fatal(text, args, err)
			}
			if plan := q.plans.filteredCount.Load(); plan == nil || len(plan.terms) != 5 || plan.terms[0].op != "> ?" {
				t.Fatal("expected the original five-term count plan")
			}
		}
	}
}

// TestScopedCountPlan keeps current policy values and soft-delete visibility on every execution.
func TestScopedCountPlan(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"live", "tenant", "removed"}, Deleted: "removed"}
	start := m.PrepareQuery[int, planQuery](nil)
	live := BindColumn[int, bool](&m, 0)
	tenant := int64(1)
	db := DB{cfg: &Config{Dialect: Postgres, Policy: func(context.Context, Route) ([]Constraint, error) {
		if tenant == 0 {
			return nil, ErrScope
		}
		return []Constraint{{Column: "tenant", Value: tenant}}, nil
	}}}
	for _, value := range []int64{1, 2, 3} {
		tenant = value
		q := start(db).Filter(live.Eq(tenant == 1)).Query
		q.deletedOnly = tenant == 3
		scoped, err := secureQuery(t.Context(), q, db, false)
		if err != nil {
			t.Fatal(err)
		}
		want := `SELECT COUNT(*) FROM "items" WHERE "live" = $1 AND "tenant" = $2 AND "removed" IS NULL`
		if q.deletedOnly {
			want = strings.Replace(want, "IS NULL", "IS NOT NULL", 1)
		}
		text, args, err := selectSQL(t.Context(), scoped, db, "COUNT(*)", true)
		if err != nil || text != want || !slices.Equal(args, []any{tenant == 1, tenant}) {
			t.Fatal(text, args, err)
		}
	}
	tenant = 0
	if _, err := start(db).Filter(live.Eq(true)).Count(t.Context()); !errors.Is(err, ErrScope) {
		t.Fatalf("cached count bypassed policy, err %v", err)
	}
}

// TestConcurrentFilteredCounts checks competing publications and fresh parameter values.
func TestConcurrentFilteredCounts(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"live", "id"}}
	start := m.PrepareQuery[int, planQuery](nil)
	live := BindColumn[int, bool](&m, 0)
	id := BindColumn[int, int](&m, 1)
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			d := DB{cfg: &Config{Dialect: []Dialect{SQLite, Postgres, MySQL}[i%3]}}
			for j := range 16 {
				q := start(d).Filter(live.Eq(j%2 == 0), id.Gt(i)).Query
				text, args, err := selectSQL(t.Context(), q, d, "COUNT(*)", true)
				if err != nil || !strings.HasSuffix(text, " > "+d.param(2)) || !slices.Equal(args, []any{j%2 == 0, i}) {
					t.Error(text, args, err)
					return
				}
			}
		})
	}
	wg.Wait()
}
