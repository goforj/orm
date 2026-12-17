package integration_test

import (
	"fmt"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// BenchmarkUpsert measures repeated replacements without a readback or ID assignment.
func BenchmarkUpsert(b *testing.B) {
	for _, size := range []int{1, 100} {
		b.Run(fmt.Sprintf("rows-%d", size), func(b *testing.B) {
			ctx := b.Context()
			db := orm.Open(poolFor(b, orm.SQLite), orm.Config{Dialect: orm.SQLite})
			q := dashboard.Monitor{}.Query(db)
			key := orm.Conflict{Columns: []string{"name"}, Update: []string{"enabled"}}
			rows := make([]dashboard.Monitor, size)
			for i := range rows {
				rows[i].Name = fmt.Sprintf("endpoint-%d", i)
			}
			if err := q.Upsert(ctx, rows, key); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				for i := range rows {
					rows[i].Enabled = !rows[i].Enabled
				}
				if err := q.Upsert(ctx, rows, key); err != nil {
					b.Fatal(err)
				}
			}
			n, err := q.Where("enabled = ?", rows[0].Enabled).Count(ctx)
			if err != nil || n != int64(size) {
				b.Fatal(n, err)
			}
		})
	}
}
