package benchmarks

import (
	"fmt"
	"testing"

	"goforj.dev/orm/dashboard"
	"goforj.dev/sqlite/gorm"
)

// BenchmarkSQLiteBatchKeys tracks the cost of returning exact IDs for identical rows across batch sizes.
func BenchmarkSQLiteBatchKeys(b *testing.B) {
	for _, size := range []int{4, 7, 8, 16, 31, 32, 128} {
		b.Run(fmt.Sprintf("rows=%d", size), func(b *testing.B) {
			tx := writeFixture(b, sqlite.Open(":memory:"))
			q := dashboard.Monitor{}.Query(nativeSession(tx))
			rows := make([]dashboard.Monitor, size)
			for i := range rows {
				rows[i] = dashboard.Monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			}
			ctx := b.Context()
			next := int64(seedRows + 1)
			b.ReportAllocs()
			for b.Loop() {
				if err := q.InsertMany(ctx, rows); err != nil {
					b.Fatal(err)
				}
				for i := range rows {
					if rows[i].ID != next {
						b.Fatalf("row %d has ID %d, want %d", i, rows[i].ID, next)
					}
					rows[i].ID = 0
					next++
				}
			}
			checkInserted(b, tx, int64(b.N*size))
		})
	}
}
