package benchmarks

import (
	"testing"

	"github.com/goforj/orm"
	"github.com/goforj/orm/dashboard"
	legacy "github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
)

// BenchmarkFailureReport compares a page with filtered counts through the two generated APIs.
func BenchmarkFailureReport(b *testing.B) {
	type summary struct {
		ID       int64
		Name     string
		Failures int64
	}
	for _, d := range databaseDialects() {
		for _, backend := range []string{"goforj", "native"} {
			b.Run(d.Name()+"/"+backend, func(b *testing.B) {
				tx := writeFixture(b, d)
				if err := tx.Exec("UPDATE checks SET status='down' WHERE monitor_id>1").Error; err != nil {
					b.Fatal(err)
				}
				db := nativeSession(tx)
				ctx := b.Context()
				read := func() ([]summary, error) {
					if backend == "native" {
						m := dashboard.Monitor{}
						page := m.Query(db).Where("enabled = ?", true).OrderBy("id").Limit(32)
						failed := m.WithChecks().Where("status = ?", "down")
						return orm.ProjectWith[summary](ctx, page, failed.Count("Failures"))
					}
					m := uptime.Monitor{}
					page := m.Query(tx).Where("enabled = ?", true).OrderBy("id").Limit(32)
					failed := m.WithChecks().Where("status = ?", "down")
					return legacy.ProjectWith[summary](ctx, page, failed.Count("Failures"))
				}
				rows, err := read()
				if err != nil || len(rows) != 32 || rows[0].ID != 1 || rows[0].Failures != 0 || rows[31].ID != 32 || rows[31].Failures != checksPerMonitor {
					b.Fatal(rows, err)
				}
				b.ReportAllocs()
				for b.Loop() {
					if _, err := read(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
