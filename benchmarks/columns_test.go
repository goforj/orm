package benchmarks

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// typedFilter includes selector construction in the cost of compiling an ordinary query.
func typedFilter(ctx context.Context, db orm.DB) (string, int, error) {
	m := dashboard.Monitor{}.Columns()
	return dashboard.Monitor{}.Query(db).Filter(m.Enabled.Eq(true), m.ID.Gt(1)).Sort(m.Name.Asc()).Inspect(ctx)
}

// pluralFilter compiles the same predicate with generated column functions.
func pluralFilter(ctx context.Context, db orm.DB) (string, int, error) {
	return db.Query[dashboard.Monitor]().
		Filter(dashboard.Monitors().Enabled.Eq(true), dashboard.Monitors().ID.Gt(1)).
		Sort(dashboard.Monitors().Name.Asc()).Inspect(ctx)
}

// TestTypedFilter checks the generated query against the released filter path and its allocation budget.
func TestTypedFilter(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	expected, n, err := dashboard.Monitor{}.Query(db).Where("enabled = ?", true).Where("id > ?", int64(1)).OrderBy("name").Inspect(ctx)
	if err != nil || n != 2 {
		t.Fatal(expected, n, err)
	}
	for _, build := range []func(context.Context, orm.DB) (string, int, error){typedFilter, pluralFilter} {
		count := testing.AllocsPerRun(100, func() {
			text, params, err := build(ctx, db)
			if err != nil || text != expected || params != n {
				t.Fatal(text, params, err)
			}
		})
		// Race instrumentation can add a single allocation to the typed call.
		if count > 8 {
			t.Fatalf("typed filter used %.0f allocations, budget 8", count)
		}
	}
}

// BenchmarkFilterSyntax compares equivalent statements without executing a database query.
func BenchmarkFilterSyntax(b *testing.B) {
	ctx := b.Context()
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	for _, tc := range []struct {
		name  string
		build func(context.Context, orm.DB) (string, int, error)
	}{
		{"typed", typedFilter},
		{"plural", pluralFilter},
		{"original", func(ctx context.Context, db orm.DB) (string, int, error) {
			return dashboard.Monitor{}.Query(db).Where("enabled = ?", true).Where("id > ?", int64(1)).OrderBy("name").Inspect(ctx)
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				text, n, err := tc.build(ctx, db)
				if err != nil || text == "" || n != 2 {
					b.Fatal(text, n, err)
				}
			}
		})
	}
	b.Run("gorm", func(b *testing.B) {
		dry, err := gorm.Open(postgres.New(postgres.Config{Conn: new(sql.DB)}), &gorm.Config{
			DryRun: true, DisableAutomaticPing: true,
		})
		if err != nil {
			b.Fatal(err)
		}
		dry = dry.WithContext(ctx)
		b.ReportAllocs()
		for b.Loop() {
			r := dry.Where("enabled = ? AND id > ?", true, int64(1)).Order("name ASC").Find(&[]monitor{})
			if r.Error != nil || r.Statement.SQL.Len() == 0 || len(r.Statement.Vars) != 2 {
				b.Fatal(r.Statement.SQL.String(), r.Statement.Vars, r.Error)
			}
		}
	})
}

// typedGraph includes path construction and the SQL compiler in the allocation budget.
func typedGraph(ctx context.Context, db orm.DB) (string, int, error) {
	m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
	active := dashboard.Monitor{}.Query(db).Filter(m.Enabled.Eq(true))
	down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
	public := active.Filter(m.Name.NotLike("internal-%"))
	return public.WhereHas(down).Sort(m.ID.Desc()).Limit(32).WithChecks().Inspect(ctx)
}

// TestTypedGraphBudget guards the whole consumer expression, including the child filter.
func TestTypedGraphBudget(t *testing.T) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	n := testing.AllocsPerRun(100, func() {
		query, args, err := typedGraph(t.Context(), db)
		if err != nil || query == "" || args != 3 {
			t.Fatal(query, args, err)
		}
	})
	// Leave room for race instrumentation and compiler differences.
	if n > 27 {
		t.Fatalf("typed relationship query used %.0f allocations, budget 27", n)
	}
}

// BenchmarkTypedGraph isolates the cost of building and inspecting a relationship query.
func BenchmarkTypedGraph(b *testing.B) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	b.ReportAllocs()
	for b.Loop() {
		if _, n, err := typedGraph(b.Context(), db); err != nil || n != 3 {
			b.Fatal(n, err)
		}
	}
}

// TestRelationshipAllocations keeps the preload budget on this revision, separate from the historical harness.
func TestRelationshipAllocations(t *testing.T) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	n := testing.AllocsPerRun(100, func() {
		q := dashboard.Monitor{}.Query(db).WithChecks(dashboard.Check{}.WithNotes())
		runtime.KeepAlive(q)
	})
	if n > 3 {
		t.Fatalf("nested preload used %.0f allocations, budget 3", n)
	}
}

// TestSelectorAllocations keeps column access cheap enough to use inside a request.
func TestSelectorAllocations(t *testing.T) {
	m := dashboard.Monitors()
	n := testing.AllocsPerRun(1000, func() {
		m = dashboard.Monitors()
	})
	runtime.KeepAlive(m)
	if n != 0 {
		t.Fatalf("dashboard.Monitors allocated %.1f times per call", n)
	}
}

// TestNullableAssignmentAllocations catches taking the address of every scalar for a custom encoder.
func TestNullableAssignmentAllocations(t *testing.T) {
	field := dashboard.Monitors().OwnerID
	var set, clear orm.Assignment[dashboard.Monitor]
	n := testing.AllocsPerRun(100, func() {
		set = field.Set(42)
		clear = field.SetNull()
	})
	runtime.KeepAlive(set)
	runtime.KeepAlive(clear)
	if n != 0 {
		t.Fatalf("small integer and NULL assignments used %.0f allocations", n)
	}
}

// TestNullableFilterAllocations allows one retained argument slice per condition.
// Small scalar values should not need individual pointer allocations.
func TestNullableFilterAllocations(t *testing.T) {
	field := dashboard.Monitors().OwnerID
	var one, list orm.Condition[dashboard.Monitor]
	n := testing.AllocsPerRun(100, func() {
		one = field.Eq(42)
		list = field.In(7, 9, 42)
	})
	runtime.KeepAlive(one)
	runtime.KeepAlive(list)
	if n > 2 {
		t.Fatalf("nullable equality and membership used %.0f allocations, want at most 2", n)
	}
}

// BenchmarkDynamicFilters builds the same immutable query in a loop or one call.
func BenchmarkDynamicFilters(b *testing.B) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.SQLite})
	base := db.Query[dashboard.Monitor]()
	for _, n := range []int{2, 8, 32, 128} {
		conditions := make([]orm.Condition[dashboard.Monitor], n)
		for i := range conditions {
			conditions[i] = dashboard.Monitors().ID.Gt(int64(i))
		}
		for _, mode := range []string{"chain", "together"} {
			b.Run(fmt.Sprintf("%s/%d", mode, n), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					q := base
					if mode == "chain" {
						for _, c := range conditions {
							q = q.Filter(c)
						}
					} else {
						q = q.Filter(conditions...)
					}
					if _, size, err := q.Inspect(b.Context()); err != nil || size != n {
						b.Fatal(size, err)
					}
				}
			})
		}
	}
}
