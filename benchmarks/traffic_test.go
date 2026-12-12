package benchmarks

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goforj/orm/native"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// monitorTraffic records one cumulative failure count and four fixed history buckets per monitor.
type monitorTraffic struct {
	pool   *workloadPool
	ids    [32][]string
	read   func([]string) ([]counterRow, error)
	record func(string, string) error
}

// newMonitorTraffic shares a private fixture and the same transaction boundaries across clients.
func newMonitorTraffic(t testing.TB, d gorm.Dialector, api string, connections int) monitorTraffic {
	t.Helper()
	db, pool, name := workloadFixture(t, d)
	// Slow query diagnostics can split a benchmark result while SQLite waits for its writer.
	db.Logger = logger.Discard
	pool.SetMaxOpenConns(connections)
	pool.SetMaxIdleConns(connections)
	warmPool(t, pool, d.Name() == "sqlite")
	traffic := monitorTraffic{pool: pool}
	var seed []counterRow
	for i := range traffic.ids {
		for j := range 5 {
			id := fmt.Sprintf("%02d-%d", i, j)
			traffic.ids[i] = append(traffic.ids[i], id)
			seed = append(seed, counterRow{ID: id})
		}
	}
	if err := db.Table(name).Create(&seed).Error; err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	query := prepareCounter(name)
	selectSQL := bindSQL("SELECT id,hits FROM "+name+" WHERE id IN (?,?,?,?,?) ORDER BY id", db.Name() == "postgres")
	updateSQL := bindSQL("UPDATE "+name+" SET hits=hits+? WHERE id=?", db.Name() == "postgres")
	var session native.DB
	var model native.Model[counterRow]
	if api == "native" {
		// The native operations below each execute a single statement. Count successful
		// operations separately because database/sql owns its concrete transaction type.
		session = native.Open(pool.DB, native.Config{Dialect: native.Dialect(d.Name()), Hooks: native.Hooks{Observe: func(_ native.Event, _ time.Duration, err error) {
			if err == nil {
				pool.statements.Add(1)
			}
		}}})
		model = native.Model[counterRow]{Name: name, Columns: []string{"id", "hits"}, Bind: func(r *counterRow, a []any) { a[0], a[1] = &r.ID, &r.Hits }}
	}
	traffic.read = func(ids []string) ([]counterRow, error) {
		switch api {
		case "native":
			return model.Query(session).Where("id IN ?", ids).OrderBy("id").All(ctx)
		case "goforj":
			return query(db).WhereIDs(ids).All(ctx)
		case "gorm":
			var rows []counterRow
			err := db.WithContext(ctx).Table(name).Where("id IN ?", ids).Order("id").Find(&rows).Error
			return rows, err
		default:
			return readHistory(ctx, pool, selectSQL, ids)
		}
	}
	traffic.record = func(total, bucket string) error {
		if api == "native" {
			err := session.Transaction(ctx, func(tx native.DB) error {
				for _, id := range []string{total, bucket} {
					if _, err := model.Query(tx).Where("id = ?", id).Add(ctx, "hits", 1); err != nil {
						return err
					}
				}
				return nil
			})
			if err == nil {
				pool.commits.Add(1)
			}
			return err
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, id := range []string{total, bucket} {
				var err error
				switch api {
				case "goforj":
					_, err = query(tx).WhereID(id).Add(ctx, "hits", 1)
				case "gorm":
					err = tx.Table(name).Where("id = ?", id).UpdateColumn("hits", gorm.Expr("hits + ?", 1)).Error
				default:
					_, err = tx.Statement.ConnPool.ExecContext(ctx, updateSQL, 1, id)
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
	}
	for _, ids := range traffic.ids {
		if err := traffic.check(ids, 0); err != nil {
			t.Fatal(err)
		}
	}
	pool.statements.Store(0)
	pool.commits.Store(0)
	return traffic
}

// readHistory provides a database/sql control for the same five-row snapshot.
func readHistory(ctx context.Context, pool *workloadPool, query string, ids []string) ([]counterRow, error) {
	rows, err := pool.QueryContext(ctx, query, ids[0], ids[1], ids[2], ids[3], ids[4])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]counterRow, 0, len(ids))
	for rows.Next() {
		var r counterRow
		if err := rows.Scan(&r.ID, &r.Hits); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// check rejects torn snapshots even when a concurrent writer changes the expected total.
func (m *monitorTraffic) check(ids []string, want int64) error {
	rows, err := m.read(ids)
	if err != nil {
		return err
	}
	if len(rows) != len(ids) {
		return fmt.Errorf("got %d history rows", len(rows))
	}
	var sum int64
	for i, r := range rows {
		if r.ID != ids[i] {
			return fmt.Errorf("got %s, want %s", r.ID, ids[i])
		}
		if i > 0 {
			sum += r.Hits
		}
	}
	if sum != rows[0].Hits || want >= 0 && sum != want {
		return fmt.Errorf("%s total %d, buckets %d, expected %d", ids[0], rows[0].Hits, sum, want)
	}
	return nil
}

// monitorIndex concentrates half the requests on two monitors and rotates through the rest.
func monitorIndex(i int) int {
	if i%2 == 0 {
		return (i / 2) % 2
	}
	return 2 + (i/2)%30
}

// run uses a deterministic sequence so worker scheduling cannot change the expected counts.
func (m *monitorTraffic) run(t testing.TB, workers, n int, samples []time.Duration) {
	var next atomic.Int64
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				start := time.Now()
				var err error
				if i%8 == 0 {
					ids := m.ids[monitorIndex(i/8)]
					err = m.record(ids[0], ids[1+(i/32)%4])
				} else {
					err = m.check(m.ids[monitorIndex(i-1-i/8)], -1)
				}
				if err != nil {
					t.Error(err)
					return
				}
				if i < len(samples) {
					samples[i] = time.Since(start)
				}
			}
		})
	}
	group.Wait()
}

// verify checks the connection and query budgets before issuing any verification reads.
func (m *monitorTraffic) verify(t testing.TB, n int) {
	t.Helper()
	writes := (n + 7) / 8
	if got := m.pool.commits.Load(); got != int64(writes) {
		t.Fatal("commits", got, writes)
	}
	if got := m.pool.statements.Load(); got != int64(n+writes) {
		t.Fatal("statements", got, n+writes)
	}
	if got := m.pool.Stats().InUse; got != 0 {
		t.Fatal("connections", got)
	}
	var totals [32]int64
	for i := range writes {
		totals[monitorIndex(i)]++
	}
	for i, ids := range m.ids {
		if err := m.check(ids, totals[i]); err != nil {
			t.Fatal(err)
		}
	}
}

// TestMonitorTraffic exercises partial cycles with more workers than connections.
func TestMonitorTraffic(t *testing.T) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj", "native"} {
			t.Run(d.Name()+"/"+api, func(t *testing.T) {
				m := newMonitorTraffic(t, d, api, 4)
				m.run(t, 8, 513, nil)
				m.verify(t, 513)
			})
		}
	}
}

// BenchmarkMonitorTraffic measures snapshot reads and atomic failure counts at three pool sizes.
func BenchmarkMonitorTraffic(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj", "native"} {
			for _, size := range [][2]int{{1, 1}, {8, 4}, {8, 8}} {
				b.Run(fmt.Sprintf("%s/%s/%dw-%dc", d.Name(), api, size[0], size[1]), func(b *testing.B) {
					m := newMonitorTraffic(b, d, api, size[1])
					samples := make([]time.Duration, min(b.N, 65536))
					before := m.pool.Stats()
					b.ReportAllocs()
					b.ResetTimer()
					m.run(b, size[0], b.N, samples)
					b.StopTimer()
					after := m.pool.Stats()
					m.verify(b, b.N)
					reportTraffic(b, samples, before, after)
				})
			}
		}
	}
}
