package benchmarks

import (
	"slices"
	"strings"
	"testing"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// BenchmarkCheckImport measures 2,048 observations inside an existing transaction.
// Native GORM fills IDs on Create. The other callers only need confirmation.
func BenchmarkCheckImport(b *testing.B) {
	for _, d := range databaseDialects() {
		b.Run(d.Name(), func(b *testing.B) {
			db, err := gorm.Open(d, &gorm.Config{SkipDefaultTransaction: true})
			if err != nil {
				b.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { pool.Close() })
			for _, api := range []string{"sql", "gorm", "callbacks", "direct"} {
				b.Run(api, func(b *testing.B) { measureCheckImport(b, fixture(b, db), api) })
			}
		})
	}
}

// measureCheckImport restores the fixture outside the timer so index size stays constant.
func measureCheckImport(b *testing.B, db *gorm.DB, api string) {
	ctx := b.Context()
	rows := make([]uptime.Check, 2048)
	native := make([]check, len(rows))
	for i := range rows {
		rows[i] = uptime.Check{MonitorID: int64(i%seedRows + 1), Status: "up"}
		native[i] = check{MonitorID: rows[i].MonitorID, Status: rows[i].Status}
	}
	size := 1024
	if db.Name() == "sqlite" {
		size = 128
	}
	sql := bindSQL("INSERT INTO checks (monitor_id,status) VALUES "+strings.TrimSuffix(strings.Repeat("(?,?),", size), ","), db.Name() == "postgres")
	run := func() error {
		switch api {
		case "direct":
			return uptime.Check{}.Query(db).InsertDirect(ctx, rows)
		case "callbacks":
			return uptime.Check{}.Query(db).InsertManyWithoutIDs(ctx, rows)
		case "gorm":
			return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				return tx.Omit("Notes").CreateInBatches(&native, size).Error
			})
		default:
			return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				args := make([]any, 0, size*2)
				for batch := range slices.Chunk(rows, size) {
					args = args[:0]
					for _, r := range batch {
						args = append(args, r.MonitorID, r.Status)
					}
					if _, err := tx.Statement.ConnPool.ExecContext(ctx, sql, args...); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}
	if err := db.SavePoint("initial").Error; err != nil {
		b.Fatal(err)
	}
	if err := run(); err != nil {
		b.Fatal(err)
	}
	if n, err := (uptime.Check{}).Query(db).Where("status = ?", "up").Count(ctx); err != nil || n != int64(len(rows)) {
		b.Fatal(n, err)
	}
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		if err := db.RollbackTo("initial").Error; err != nil {
			b.Fatal(err)
		}
		for i := range native {
			native[i].ID = 0
		}
		b.StartTimer()
		if err := run(); err != nil {
			b.Fatal(err)
		}
	}
}
