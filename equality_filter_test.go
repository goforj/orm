package orm

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// equalityQuery preserves fluent methods around the ordinary model constructor.
func equalityQuery(m *Model[int], db DB) planQuery {
	return planQuery{Bound[int, int, planQuery]{Query: m.Query(db), wrap: func(b Bound[int, int, planQuery]) planQuery { return planQuery{b} }}}
}

// assertEqualitySQL checks both constructors against an independently specified result.
func assertEqualitySQL(t *testing.T, queries []Query[int], wantSQL string, wantArgs []any) {
	t.Helper()
	for i, q := range queries {
		secured, err := secureQuery(t.Context(), q, q.db, false)
		if err != nil {
			t.Fatalf("constructor %d: %v", i, err)
		}
		text, args, err := selectSQL(t.Context(), secured, secured.db, "COUNT(*)", true)
		if err != nil || text != wantSQL || !reflect.DeepEqual(args, wantArgs) {
			t.Fatalf("constructor %d: SQL %q, args %#v, error %v; want %q, %#v", i, text, args, err, wantSQL, wantArgs)
		}
	}
}

// TestEqualityFilterExpansionParity preserves binding order through sets and grouped branches.
func TestEqualityFilterExpansionParity(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	for _, test := range []struct {
		name  string
		build func(planQuery) planQuery
		where string
		args  []any
	}{
		{"single", func(q planQuery) planQuery { return q.WhereID(7) }, `"id" = $1`, []any{7}},
		{"empty inclusion", func(q planQuery) planQuery { return q.WhereID(7).WhereIDs(nil) }, `"id" = $1 AND 1=0`, []any{7}},
		{"empty exclusion", func(q planQuery) planQuery { return q.WhereID(7).WhereNotIn("a", []int{}) }, `"id" = $1`, []any{7}},
		{"set", func(q planQuery) planQuery { return q.WhereID(7).WhereIn("a", []int{2, 3}) }, `"id" = $1 AND "a" IN ($2,$3)`, []any{7, 2, 3}},
		{"disjunction", func(q planQuery) planQuery { return q.WhereID(7).Where("a = ? OR b = ?", 2, 3) }, `"id" = $1 AND ("a" = $2 OR "b" = $3)`, []any{7, 2, 3}},
		{"combined groups", func(q planQuery) planQuery {
			return q.WhereID(7).WhereAny(q.Where("a = ?", 2), q.Where("b = ?", 3)).WhereNot(q.WhereID(8))
		}, `"id" = $1 AND ("a" = $2 OR "b" = $3) AND NOT ("id" = $4)`, []any{7, 2, 3, 8}},
		{"empty alternative", func(q planQuery) planQuery { return q.WhereAny(q.WhereIDs(nil), q.WhereID(7)) }, `("id" = $1)`, []any{7}},
		{"empty negation", func(q planQuery) planQuery { return q.WhereID(7).WhereNot(q.WhereIDs(nil)) }, `"id" = $1`, []any{7}},
	} {
		t.Run(test.name, func(t *testing.T) {
			prepared := test.build(start(db)).Query
			ordinary := test.build(equalityQuery(&m, db)).Query
			for range 2 {
				assertEqualitySQL(t, []Query[int]{prepared, ordinary}, `SELECT COUNT(*) FROM "items" WHERE `+test.where, test.args)
			}
		})
	}
}

// TestEqualityFilterBranchReuseParity protects frozen operands while sibling queries expand.
func TestEqualityFilterBranchReuseParity(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "b"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	for _, root := range []planQuery{start(db), equalityQuery(&m, db)} {
		value := []byte("first")
		base := root.Where("a = ?", value)
		left, right := base.WhereID(7), base.WhereID(8)
		long := left.Where("b > ?", 1).Where("b < ?", 9).Where("a <> ?", "other").Where("id <> ?", 5)
		value[0] = 'X'
		for range 2 {
			assertEqualitySQL(t, []Query[int]{long.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" = $1 AND "id" = $2 AND "b" > $3 AND "b" < $4 AND "a" <> $5 AND "id" <> $6`, []any{[]byte("first"), 7, 1, 9, "other", 5})
			assertEqualitySQL(t, []Query[int]{right.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" = $1 AND "id" = $2`, []any{[]byte("first"), 8})
			assertEqualitySQL(t, []Query[int]{left.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" = $1 AND "id" = $2`, []any{[]byte("first"), 7})
			assertEqualitySQL(t, []Query[int]{base.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" = $1`, []any{[]byte("first")})
		}
	}
}

// TestEqualityFilterVisibilityParity keeps policy and soft deletion outside caller groups.
func TestEqualityFilterVisibilityParity(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a", "tenant", "deleted"}, Deleted: "deleted"}
	start := m.PrepareQuery[int, planQuery](nil)
	db := DB{cfg: &Config{Dialect: Postgres, Policy: func(_ context.Context, route Route) ([]Constraint, error) {
		if route.Table != "items" || route.Write {
			t.Fatal(route)
		}
		return []Constraint{{Column: "tenant", Value: 4}}, nil
	}}}
	for _, deleted := range []bool{false, true} {
		var queries, single []Query[int]
		for _, root := range []planQuery{start(db), equalityQuery(&m, db)} {
			if deleted {
				root = root.OnlyDeleted()
			}
			single = append(single, root.WhereID(7).Query)
			queries = append(queries, root.WhereID(7).WhereAny(root.Where("a = ?", 2), root.WhereID(8)).WhereNot(root.WhereID(9)).Query)
		}
		visibility := `"deleted" IS NULL`
		if deleted {
			visibility = `"deleted" IS NOT NULL`
		}
		for range 2 {
			assertEqualitySQL(t, single, `SELECT COUNT(*) FROM "items" WHERE "id" = $1 AND "tenant" = $2 AND `+visibility, []any{7, int64(4)})
			assertEqualitySQL(t, queries, `SELECT COUNT(*) FROM "items" WHERE "id" = $1 AND ("a" = $2 OR "id" = $3) AND NOT ("id" = $4) AND "tenant" = $5 AND `+visibility, []any{7, 2, 8, 9, int64(4)})
		}
	}
	failure := errors.New("policy unavailable")
	for _, policy := range []Policy{
		func(context.Context, Route) ([]Constraint, error) { return nil, failure },
		func(context.Context, Route) ([]Constraint, error) {
			return []Constraint{{Column: "tenant", Value: nil}}, nil
		},
	} {
		db := DB{cfg: &Config{Dialect: Postgres, Policy: policy}}
		_, want := secureQuery(t.Context(), m.Query(db).Where("id = ?", 7), db, false)
		_, got := secureQuery(t.Context(), start(db).WhereID(7).Query, db, false)
		if want == nil || !errors.Is(got, want) {
			t.Fatal(got, want)
		}
	}
}

// TestEqualityFilterRejectionParity refuses filtered roots before named SQL or Load can run.
func TestEqualityFilterRejectionParity(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	for _, root := range []planQuery{start(db), equalityQuery(&m, db)} {
		if err := (SQLStatement{}).Bind(root.Query).err; err != nil {
			t.Fatal(err)
		}
		if err := root.Load(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
		base := root.WhereID(7)
		for _, q := range []Query[int]{base.Query, base.Where("a = ?", 2).Query, base.Query} {
			if _, err := (SQLStatement{}).Bind(q).Exec(t.Context()); err == nil || !strings.Contains(err.Error(), "cannot inherit filters") {
				t.Fatal(err)
			}
			if err := q.Load(t.Context(), nil); err == nil || err.Error() != "Load requires a plain root" {
				t.Fatal(err)
			}
		}
		for _, invalid := range []planQuery{root.WhereAny(), root.WhereAny(root), base.WhereAny(root.WhereID(8).Limit(1))} {
			if _, _, err := invalid.Inspect(t.Context()); err == nil {
				t.Fatal("accepted an invalid branch")
			}
		}
	}
}

// TestEqualityEmptyBranches keeps sibling comparisons independent after ignored exclusions.
func TestEqualityEmptyBranches(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "a"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	column := BindColumn[int, int](&m, 1)
	base := start(db).Filter(column.NotIn(), column.NotIn())
	left := base.Filter(column.Gt(1))
	right := base.Filter(column.Lt(9))
	assertEqualitySQL(t, []Query[int]{left.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" > $1`, []any{1})
	assertEqualitySQL(t, []Query[int]{right.Query}, `SELECT COUNT(*) FROM "items" WHERE "a" < $1`, []any{9})
}
