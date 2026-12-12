package benchmarks

import (
	"fmt"
	"os"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// BenchmarkUpdateEach compares distinct edits with one savepoint per batch in both paths.
func BenchmarkUpdateEach(b *testing.B) {
	d := gorm.Dialector(sqlite.Open(":memory:"))
	if dsn := os.Getenv("ORM_POSTGRES_DSN"); dsn != "" {
		d = postgres.Open(dsn)
	}
	if dsn := os.Getenv("ORM_MYSQL_DSN"); dsn != "" {
		d = mysql.Open(dsn)
	}
	db, err := gorm.Open(d)
	if err != nil {
		b.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		b.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	b.Cleanup(func() { pool.Close() })
	for _, mode := range []string{"loop", "batch"} {
		b.Run(d.Name()+"/"+mode, func(b *testing.B) {
			tx := fixture(b, db)
			ctx := b.Context()
			var plans [2]map[int64]uptime.MonitorStatusUpdate
			for i := range plans {
				plans[i] = make(map[int64]uptime.MonitorStatusUpdate, batchSize)
				for id := int64(1); id <= batchSize; id++ {
					plans[i][id] = uptime.MonitorStatusUpdate{LastStatus: fmt.Sprintf("%d-%d", i, id)}
				}
			}
			index := 0
			for b.Loop() {
				index = 1 - index
				edits := plans[index]
				if mode == "batch" {
					n, err := orm.UpdateEach(ctx, uptime.Monitor{}.Query(tx), edits)
					if err != nil || n != batchSize {
						b.Fatal(n, err)
					}
				} else if err := tx.Transaction(func(inner *gorm.DB) error {
					q := uptime.Monitor{}.Query(inner)
					for id, edit := range edits {
						n, err := q.WhereID(id).Update(ctx, edit)
						if err != nil {
							return err
						}
						if n != 1 {
							return fmt.Errorf("updated %d rows for %d", n, id)
						}
					}
					return nil
				}); err != nil {
					b.Fatal(err)
				}
			}
			rows, err := uptime.Monitor{}.Query(tx).Limit(batchSize).All(ctx)
			if err != nil || len(rows) != batchSize {
				b.Fatal(len(rows), err)
			}
			for _, row := range rows {
				if row.LastStatus != plans[index][row.ID].LastStatus {
					b.Fatal(row)
				}
			}
		})
	}
}
