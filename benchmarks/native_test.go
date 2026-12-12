package benchmarks

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
	"gorm.io/gorm"
)

// nativeSession borrows the same transaction as the controls, including its temporary tables.
func nativeSession(tx *gorm.DB) native.DB {
	raw := tx.Statement.ConnPool.(*sql.Tx)
	pool, err := tx.DB()
	if err != nil {
		panic(err)
	}
	return native.Open(pool, native.Config{Dialect: native.Dialect(tx.Name())}).BindTx(raw)
}

// nativeClient includes model binding in every measured operation.
func nativeClient(ctx context.Context, tx *gorm.DB) client {
	db := nativeSession(tx)
	return client{
		insert: func() (int64, error) {
			m := dashboard.Monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			err := m.Query(db).Insert(ctx, &m)
			return m.ID, err
		},
		bulkInsert: func() (int64, error) {
			rows := make([]dashboard.Monitor, batchSize)
			for i := range rows {
				rows[i] = dashboard.Monitor{Name: "new", Enabled: true, LastStatus: "ready"}
			}
			err := rows[0].Query(db).InsertMany(ctx, rows)
			return rows[len(rows)-1].ID, err
		},
		update: func(n int, s string) (int64, error) {
			return dashboard.Monitor{}.Query(db).Where("id BETWEEN ? AND ?", 1, n).Update(ctx, dashboard.Status{LastStatus: s})
		},
		byID: func() (int64, error) { m, err := dashboard.Monitor{}.Query(db).ByID(ctx, 1); return m.ID, err },
		page: func(children bool) (int64, error) {
			q := dashboard.Monitor{}.Query(db)
			if children {
				q = q.WithChecks()
			}
			rows, err := q.Limit(batchSize).All(ctx)
			n := len(rows)
			for _, m := range rows {
				n += len(m.Checks)
			}
			return int64(n), err
		},
	}
}

// nativePage exercises a filtered page and optional polymorphic graph.
func nativePage(ctx context.Context, tx *gorm.DB, nested bool) func() ([]dashboard.Monitor, error) {
	db := nativeSession(tx)
	return func() ([]dashboard.Monitor, error) {
		q := dashboard.Monitor{}.Query(db)
		if nested {
			q = q.WithChecks(dashboard.Check{}.WithNotes())
		}
		return q.Where("enabled = ?", true).OrderByDesc("id").Limit(batchSize).All(ctx)
	}
}

// TestNativeGraph checks attachment identities, duplicate owner IDs and discriminator filtering.
func TestNativeGraph(t *testing.T) {
	for _, d := range databaseDialects() {
		t.Run(d.Name(), func(t *testing.T) {
			db, err := gorm.Open(d)
			if err != nil {
				t.Fatal(err)
			}
			pool, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { pool.Close() })
			tx := graphFixture(t, db)
			rows, err := nativePage(t.Context(), tx, true)()
			if err != nil || len(rows) != batchSize {
				t.Fatal(len(rows), err)
			}
			for i, m := range rows {
				if m.ID != int64(seedRows-1-2*i) || len(m.Checks) != 3 {
					t.Fatal(m)
				}
				for _, c := range m.Checks {
					if c.MonitorID != m.ID || len(c.Notes) != 2 {
						t.Fatal(c)
					}
					for _, n := range c.Notes {
						if n.OwnerID != c.ID || n.OwnerKind != "check" {
							t.Fatal(n)
						}
					}
				}
			}
		})
	}
}

// BenchmarkConcurrentLookup compares eight readers competing for four pooled connections.
func BenchmarkConcurrentLookup(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "sql_prepared", "gorm", "goforj", "native", "native_prepared"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				db, pool, name := workloadFixture(b, d)
				warmPool(b, pool, d.Name() == "sqlite")
				ctx := b.Context()
				switch api {
				case "sql_prepared":
					stmt, err := pool.DB.PrepareContext(ctx, bindSQL("SELECT id,hits FROM "+name+" WHERE id=? LIMIT 1", db.Name() == "postgres"))
					if err != nil {
						b.Fatal(err)
					}
					defer stmt.Close()
					measureLookups(b, pool, func() (counterRow, error) {
						var row counterRow
						err := stmt.QueryRowContext(ctx, "seed").Scan(&row.ID, &row.Hits)
						return row, err
					})
				case "native", "native_prepared":
					session := native.Open(pool.DB, native.Config{Dialect: native.Dialect(d.Name())})
					model := native.Model[counterRow]{Name: name, Columns: []string{"id", "hits"}, Bind: func(r *counterRow, d []any) { d[0], d[1] = &r.ID, &r.Hits }}
					run := func(db native.DB) error {
						measureLookups(b, pool, func() (counterRow, error) { return model.Query(db).Where("id = ?", "seed").First(ctx) })
						return nil
					}
					if api == "native_prepared" {
						if err := session.Prepared(1, run); err != nil {
							b.Fatal(err)
						}
					} else {
						run(session)
					}
				default:
					measureLookups(b, pool, newWorkloadClient(ctx, db, pool, name, api).lookup)
				}
			})
		}
	}
}

// measureLookups keeps the same warmup and pool contention for every lookup strategy.
func measureLookups(b *testing.B, pool *workloadPool, lookup func() (counterRow, error)) {
	if row, err := lookup(); err != nil || row.Hits != 1 {
		b.Fatal(row, err)
	}
	samples := make([]time.Duration, min(b.N, 65536))
	var next atomic.Int64
	var group sync.WaitGroup
	before := pool.Stats()
	b.ReportAllocs()
	b.ResetTimer()
	for range 8 {
		group.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= b.N {
					return
				}
				start := time.Now()
				r, err := lookup()
				if err != nil || r.ID != "seed" || r.Hits != 1 {
					b.Error(r, err)
					return
				}
				if i < len(samples) {
					samples[i] = time.Since(start)
				}
			}
		})
	}
	group.Wait()
	b.StopTimer()
	after := pool.Stats()
	if after.InUse != 0 {
		b.Fatal(after)
	}
	reportTraffic(b, samples, before, after)
}

// BenchmarkNativeSession isolates callback and preparation costs on a reused caller transaction.
func BenchmarkNativeSession(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, mode := range []string{"plain", "hook", "prepared"} {
			b.Run(d.Name()+"/"+mode, func(b *testing.B) {
				tx := writeFixture(b, d)
				db := nativeSession(tx)
				if mode == "hook" {
					pool, err := tx.DB()
					if err != nil {
						b.Fatal(err)
					}
					db = native.Open(pool, native.Config{Dialect: native.Dialect(d.Name()), Hooks: native.Hooks{Before: func(ctx context.Context, _ native.DB, _ native.Event) error { return ctx.Err() }}}).BindTx(tx.Statement.ConnPool.(*sql.Tx))
				}
				run := func(session native.DB) error {
					b.ReportAllocs()
					for b.Loop() {
						m, err := dashboard.Monitor{}.Query(session).ByID(b.Context(), 1)
						if err != nil || m.ID != 1 {
							b.Fatal(err, m)
						}
					}
					return nil
				}
				if mode == "prepared" {
					if err := db.Prepared(4, run); err != nil {
						b.Fatal(err)
					}
				} else if err := run(db); err != nil {
					b.Fatal(err)
				}
			})
		}
	}
}
