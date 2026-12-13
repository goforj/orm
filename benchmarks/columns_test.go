package benchmarks

import (
	"context"
	"database/sql"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// typedFilter includes selector construction in the cost of compiling an ordinary query.
func typedFilter(ctx context.Context, db orm.DB) (string, int, error) {
	m := dashboard.Monitor{}.Columns()
	return dashboard.Monitor{}.Query(db).Filter(m.Enabled.Eq(true), m.ID.Gt(1)).Sort(m.Name.Asc()).Inspect(ctx)
}

// TestTypedFilter checks the generated query against the released filter path and its allocation budget.
func TestTypedFilter(t *testing.T) {
	ctx := t.Context()
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	expected, n, err := dashboard.Monitor{}.Query(db).Where("enabled = ?", true).Where("id > ?", int64(1)).OrderBy("name").Inspect(ctx)
	if err != nil || n != 2 {
		t.Fatal(expected, n, err)
	}
	count := testing.AllocsPerRun(100, func() {
		text, params, err := typedFilter(ctx, db)
		if err != nil || text != expected || params != n {
			t.Fatal(text, params, err)
		}
	})
	// Race instrumentation can add a single allocation to the typed call.
	if count > 8 {
		t.Fatalf("typed filter used %.0f allocations, budget 8", count)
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
}
