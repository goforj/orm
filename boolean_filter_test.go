package orm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestBooleanFilterSQL guards literal selection and placeholder order across query branches.
func TestBooleanFilterSQL(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live", "archived", "removed"}}
	start := m.PrepareQuery[int, planQuery](nil)
	id := BindColumn[int, int](&m, 0)
	live := BindColumn[int, bool](&m, 1)
	archived := BindNullableColumn[int, bool](&m, 2)
	yes, no := IsTrue(live), IsFalse(live)
	for _, dialect := range []Dialect{Postgres, SQLite, MySQL, Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			db := DB{cfg: &Config{Dialect: dialect}}
			base := start(db).Query
			positive, negative, p1, p2 := "1", "0", "?", "?"
			if dialect == Postgres {
				positive, negative, p1, p2 = "TRUE", "FALSE", "$1", "$2"
			}
			check := func(q Query[int], where string, args ...any) {
				t.Helper()
				text, got, err := selectSQL(t.Context(), q, db, "COUNT(*)", true)
				want := `SELECT COUNT(*) FROM "items" WHERE ` + where
				if dialect == MySQL {
					want = strings.ReplaceAll(want, `"`, "`")
				}
				if err != nil || text != want || !slices.Equal(got, args) {
					t.Fatalf("got %q %v %v, want %q %v", text, got, err, want, args)
				}
			}
			parent := base.Filter(yes)
			for range 3 {
				check(parent, `"live" = `+positive)
				check(base.Filter(no), `"live" = `+negative)
				check(base.Filter(EqBoolLiteral(live, true)), `"live" = `+positive)
				check(base.Filter(EqBoolLiteral(live, false)), `"live" = `+negative)
				check(base.Filter(live.Is(true)), `"live" = `+positive)
				check(base.Filter(live.Is(false)), `"live" = `+negative)
				check(base.Filter(live.Eq(false)), `"live" = `+p1, false)
				check(base.Filter(id.Gt(1), EqBoolLiteral(archived, false), id.Lt(9)), `"id" > `+p1+` AND "archived" = `+negative+` AND "id" < `+p2, 1, 9)
				check(base.Filter(id.Gt(1), archived.Is(false), id.Lt(9)), `"id" > `+p1+` AND "archived" = `+negative+` AND "id" < `+p2, 1, 9)
				check(base.Filter(IsTrue(archived)), `"archived" = `+positive)
				check(base.Filter(IsFalse(archived)), `"archived" = `+negative)
				check(base.Filter(IsTrue(archived.Coalesce(live))), `COALESCE("archived","live") = `+positive)
				check(base.Filter(archived.Coalesce(live).Is(false)), `COALESCE("archived","live") = `+negative)
				check(parent.Filter(id.Eq(3)), `"live" = `+positive+` AND "id" = `+p1, 3)
				check(base.Filter(id.Gt(1), no, id.Lt(9)), `"id" > `+p1+` AND "live" = `+negative+` AND "id" < `+p2, 1, 9)
				check(base.Filter(yes.Or(IsFalse(archived))), `("live" = `+positive+` OR "archived" = `+negative+`)`)
				check(base.Filter(live.IsNull()), `"live" IS NULL`)
				check(base.Filter(live.Eq(true)), `"live" = `+p1, true)
			}
			if base.filtered() || base.plans.count.Load() == nil || base.plans.positive.Load().count.Load() == nil || base.plans.negative.Load().count.Load() == nil {
				t.Fatal("expected independent bound and fixed count plans on an unchanged parent")
			}
		})
	}
}

// TestBooleanFilterValidation prevents zero, foreign or encoded selectors from authorizing a write.
func TestBooleanFilterValidation(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"live", "other"}}
	other := m
	q := m.PrepareQuery[int, planQuery](nil)(DB{cfg: &Config{Dialect: Postgres}}).Query
	var nilColumn *Column[int, bool]
	foreign := BindColumn[int, bool](&other, 0)
	for _, invalid := range []Condition[int]{
		IsTrue(nilColumn), IsFalse(Column[int, bool]{}), IsTrue(foreign),
		EqBoolLiteral(nilColumn, true), EqBoolLiteral(Column[int, bool]{}, false), EqBoolLiteral(foreign, true),
		Column[int, bool]{}.Is(false), foreign.Is(true),
	} {
		if _, err := q.Filter(invalid).Delete(t.Context()); !errors.Is(err, errColumn) {
			t.Fatal(err)
		}
	}
	live := BindColumn[int, bool](&m, 0)
	fallback := BindNullableColumn[int, bool](&m, 1)
	m.Storage = map[string]FieldStorage{"live": {}}
	for _, invalid := range []Condition[int]{
		IsTrue(live), IsFalse(live), IsFalse(fallback.Coalesce(live)),
		EqBoolLiteral(live, false), EqBoolLiteral(fallback.Coalesce(live), true),
		live.Is(true), fallback.Coalesce(live).Is(false),
	} {
		if err := q.Filter(invalid).err; !errors.Is(err, errStoredExpression) {
			t.Fatal(err)
		}
	}
	for _, expr := range []string{"live = TRUE", "live = FALSE"} {
		if q.Where(expr).err == nil {
			t.Fatal("accepted a literal from text", expr)
		}
	}
}

// booleanTestTable lets the stateless field selectors resolve their scanner positions.
type booleanTestTable struct{}

// ORMFields supplies a fresh mapping so the test cannot reuse another model's plans.
func (booleanTestTable) ORMFields() FieldTable[int] {
	return (&Model[int]{Name: "items", Columns: []string{"active", "archived"}}).Fields()
}

// TestBooleanFieldIs checks the selector variants that delegate to Column.Is.
func TestBooleanFieldIs(t *testing.T) {
	type flag = bool
	var active Field[int, flag, booleanTestTable, [0]byte]
	var archived NullableField[int, bool, booleanTestTable, [1]byte]
	for _, value := range []bool{true, false} {
		for name, cond := range map[string]Condition[int]{"active": active.Is(value), "archived": archived.Is(value)} {
			if cond.model == nil || cond.model.Name != "items" || cond.left != name || len(cond.args) != 0 ||
				value && cond.op != equalTrue || !value && cond.op != equalFalse {
				t.Fatal(name, value, cond)
			}
		}
	}
}

// TestBooleanPlanIsolation checks scope expansion after an unrestricted session warms the cache.
func TestBooleanPlanIsolation(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live", "removed"}}
	start := m.PrepareQuery[int, planQuery](nil)
	live := BindColumn[int, bool](&m, 1)
	db := DB{cfg: &Config{Dialect: Postgres}}
	base := start(db).Filter(IsFalse(live)).Query
	if _, _, err := selectSQL(t.Context(), base, db, "COUNT(*)", true); err != nil {
		t.Fatal(err)
	}
	tenant := DB{cfg: &Config{Dialect: Postgres, Table: func(string, string) (string, error) { return "tenant_items", nil }}}
	mapped := start(tenant).Filter(IsFalse(live)).Query
	if text, _, err := selectSQL(t.Context(), mapped, tenant, "COUNT(*)", true); err != nil || text != `SELECT COUNT(*) FROM "tenant_items" WHERE "live" = FALSE` {
		t.Fatal(text, err)
	}
	m.Deleted = "removed"
	tenant.cfg.Policy = func(context.Context, Route) ([]Constraint, error) {
		return []Constraint{{Column: "id", Value: int64(7)}}, nil
	}
	scoped, err := secureQuery(t.Context(), base, tenant, false)
	if err != nil {
		t.Fatal(err)
	}
	text, args, err := selectSQL(t.Context(), scoped, tenant, "COUNT(*)", true)
	if err != nil || text != `SELECT COUNT(*) FROM "tenant_items" WHERE "live" = FALSE AND "id" = $1 AND "removed" IS NULL` || !slices.Equal(args, []any{int64(7)}) {
		t.Fatal(text, args, err)
	}
	if n := len(base.filters); n != 1 {
		t.Fatal(n)
	}
}

// TestConcurrentBooleanPlans shares each truth value across competing first columns.
func TestConcurrentBooleanPlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"a", "b"}}
	start := m.PrepareQuery[int, planQuery](nil)
	db := DB{cfg: &Config{Dialect: Postgres}}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for j := range 32 {
				k := (i + j) % 2
				c := BindColumn[int, bool](&m, k)
				cond, literal := IsTrue(c), "TRUE"
				if (i+j)%4 > 1 {
					cond, literal = IsFalse(c), "FALSE"
				}
				q := start(db).Filter(cond).Query
				text, args, err := selectSQL(t.Context(), q, db, "COUNT(*)", true)
				if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE "`+m.Columns[k]+`" = `+literal || len(args) != 0 {
					t.Error(text, args, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// TestBooleanWritePlans prevents a fixed filter from inheriting a cached equality binding.
func TestBooleanWritePlans(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live", "priority"}}
	start := m.PrepareQuery[int, planQuery](nil)
	conn := &writeCaptureConn{}
	pool := sql.OpenDB(batchConnector{conn: conn})
	defer pool.Close()
	db := Open(pool, Config{Dialect: Postgres})
	live := BindColumn[int, bool](&m, 1)
	priority := BindColumn[int, int](&m, 2)
	for _, test := range []struct {
		filter  Condition[int]
		literal string
	}{
		{live.Eq(true), ""},
		{IsTrue(live), "TRUE"},
		{IsFalse(live), "FALSE"},
		{live.Is(true), "TRUE"},
		{live.Is(false), "FALSE"},
		{live.Eq(false), ""},
	} {
		q := start(db).Filter(test.filter)
		update, remove, params := test.literal, test.literal, 0
		if test.literal == "" {
			update, remove, params = "$2", "$1", 1
		}
		if n, err := q.Update(t.Context(), priority.Set(2)); err != nil || n != 1 || conn.query != `UPDATE "items" SET "priority"=$1 WHERE "live" = `+update || len(conn.args) != params+1 {
			t.Fatal(n, err, conn.query, conn.args)
		}
		if n, err := q.Delete(t.Context()); err != nil || n != 1 || conn.query != `DELETE FROM "items" WHERE "live" = `+remove || len(conn.args) != params {
			t.Fatal(n, err, conn.query, conn.args)
		}
	}
}

// TestBooleanSharedParent keeps branches independent of their shared, cached predicate.
func TestBooleanSharedParent(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	parent := m.PrepareQuery[int, planQuery](nil)(db).Filter(IsTrue(BindColumn[int, bool](&m, 1)))
	id := BindColumn[int, int](&m, 0)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			child := parent.Filter(id.Eq(i))
			text, args, err := selectSQL(t.Context(), child.Query, db, "COUNT(*)", true)
			if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE "live" = TRUE AND "id" = $1` || !slices.Equal(args, []any{i}) {
				t.Error(text, args, err)
			}
		})
	}
	wg.Wait()
	text, args, err := selectSQL(t.Context(), parent.Query, db, "COUNT(*)", true)
	if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE "live" = TRUE` || len(args) != 0 {
		t.Fatal(text, args, err)
	}
}

// TestBooleanPlanLimits keeps unusually long identifiers out of constructor storage.
func TestBooleanPlanLimits(t *testing.T) {
	column := strings.Repeat("a", 4097)
	m := Model[int]{Name: "items", Columns: []string{column}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	q := m.PrepareQuery[int, planQuery](nil)(db).Filter(IsTrue(BindColumn[int, bool](&m, 0))).Query
	text, args, err := selectSQL(t.Context(), q, db, "COUNT(*)", true)
	if err != nil || !strings.Contains(text, column) || len(args) != 0 || q.plans.positive.Load() != nil {
		t.Fatal("unexpected caching or compilation failure", err)
	}
}

// TestFilterWrapperIsolation checks that a failed branch cannot affect a sibling or its source.
func TestFilterWrapperIsolation(t *testing.T) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	live := BindColumn[int, bool](&m, 1)
	id := BindColumn[int, int](&m, 0)
	initial, next, invalid := live.Eq(true), id.Eq(9), Condition[int]{}
	check := func(parent, sibling, rejected Query[int]) {
		t.Helper()
		if parent.err != nil || sibling.err != nil || !errors.Is(rejected.err, errColumn) {
			t.Fatal(parent.err, sibling.err, rejected.err)
		}
		text, args, err := selectSQL(t.Context(), parent, db, "COUNT(*)", true)
		if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE "live" = $1` || !slices.Equal(args, []any{true}) {
			t.Fatal(text, args, err)
		}
		text, args, err = selectSQL(t.Context(), sibling, db, "COUNT(*)", true)
		if err != nil || text != `SELECT COUNT(*) FROM "items" WHERE "live" = $1 AND "id" = $2` || !slices.Equal(args, []any{true, 9}) {
			t.Fatal(text, args, err)
		}
	}
	bound := m.PrepareQuery[int, planQuery](nil)(db).Filter(initial)
	check(bound.Query, bound.Filter(next).Query, bound.Filter(invalid).Query)
	appendOnly := AppendOnly(db, &m).Filter(initial)
	check(appendOnly.q, appendOnly.Filter(next).q, appendOnly.Filter(invalid).q)
	keyless := Keyless(db, &m).Filter(initial)
	check(keyless.q, keyless.Filter(next).q, keyless.Filter(invalid).q)
	path := newPath[int](&m, "id")
	path.child.db = db
	path = path.Filter(initial)
	sibling := path.Filter(next)
	rejected := path.Filter(invalid)
	check(path.child, sibling.child, rejected.child)
}

// BenchmarkGeneratedBooleanFilter includes the generated wrapper and SQL binding cost.
func BenchmarkGeneratedBooleanFilter(b *testing.B) {
	m := Model[int]{Name: "items", Columns: []string{"id", "live"}}
	db := DB{cfg: &Config{Dialect: Postgres}}
	start := m.PrepareQuery[int, planQuery](nil)
	live := BindColumn[int, bool](&m, 1)
	for _, style := range []string{"bound", "fixed"} {
		b.Run(style, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q := start(db)
				if style == "fixed" {
					q = q.Filter(IsTrue(live))
				} else {
					q = q.Filter(live.Eq(true))
				}
				if text, _, err := selectSQL(b.Context(), q.Query, db, "COUNT(*)", true); err != nil || text == "" {
					b.Fatal(text, err)
				}
			}
		})
	}
}
