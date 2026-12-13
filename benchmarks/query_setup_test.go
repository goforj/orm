package benchmarks

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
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
	b.Run("sql_id", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).Where("id = ?", int64(501))
		}
	})
	b.Run("typed_id", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).WhereID(501)
		}
	})
	ids := make([]int64, 256)
	for i := range ids {
		ids[i] = int64(i + 501)
	}
	b.Run("typed_ids", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).WhereIDs(ids)
		}
	})
	b.Run("compound", func(b *testing.B) {
		for b.Loop() {
			retainedQuery = uptime.Monitor{}.Query(db).
				Where("enabled = ?", true).Where("id > ?", 50).Where("name LIKE ?", "api%").
				OrderBy("name").OrderByDesc("id").Limit(32)
		}
	})
	b.Run("scoped_checks", func(b *testing.B) {
		for b.Loop() {
			checks := uptime.Monitor{}.WithChecks().Where("id > ?", 1).Where("id < ?", 500).
				OrderBy("monitor_id").OrderByDesc("id")
			retainedQuery = uptime.Monitor{}.Query(db).With(checks)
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

// BenchmarkKeyFilter includes driver binding so delayed argument conversion stays visible.
func BenchmarkKeyFilter(b *testing.B) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		b.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = pool.Close() })
	if err := db.Exec("CREATE TABLE monitors (id INTEGER PRIMARY KEY)").Error; err != nil {
		b.Fatal(err)
	}
	if err := db.Exec("INSERT INTO monitors VALUES (501),(756),(757)").Error; err != nil {
		b.Fatal(err)
	}
	ids := make([]int64, 256)
	for i := range ids {
		ids[i] = int64(501 + i)
	}
	for b.Loop() {
		count, err := uptime.Monitor{}.Query(db).WhereIDs(ids).Count(b.Context())
		if err != nil || count != 2 {
			b.Fatal(count, err)
		}
	}
}

// BenchmarkLookupFilters measures an ID lookup after composing independent application filters.
func BenchmarkLookupFilters(b *testing.B) {
	for _, dialect := range databaseDialects() {
		b.Run(dialect.Name(), func(b *testing.B) {
			db, err := gorm.Open(dialect)
			if err != nil {
				b.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { pool.Close() })
			tx := fixture(b, db)
			b.ReportAllocs()
			for b.Loop() {
				row, err := uptime.Monitor{}.Query(tx).
					Where("owner_id = ?", 1).
					Where("enabled = ?", true).
					Where("last_status = ?", "ready").
					Where("name LIKE ?", "se%").
					Where("id > ?", 0).
					ByID(b.Context(), 1)
				if err != nil || row.ID != 1 {
					b.Fatal(row.ID, err)
				}
			}
		})
	}
}
