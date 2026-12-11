package benchmarks

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// retainedQuery keeps the completed query observable without executing SQL.
var retainedQuery uptime.MonitorQuery

// BenchmarkQuerySetup measures building the query without sending a statement.
func BenchmarkQuerySetup(b *testing.B) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		b.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = pool.Close() })
	b.Run("start", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db)
		}
	})
	b.Run("page", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).Where("enabled = ?", true).OrderBy("name").Limit(32)
		}
	})
	b.Run("page_with_checks", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).Where("enabled = ?", true).OrderBy("name").Limit(32).WithChecks()
		}
	})
}
