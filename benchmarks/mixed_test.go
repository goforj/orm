package benchmarks

import (
	"database/sql"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// BenchmarkMixed measures seven lookups per committed increment across eight workers and four connections.
func BenchmarkMixed(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj"} {
			b.Run(d.Name()+"/"+api, func(b *testing.B) {
				measureMixed(b, d, api)
			})
		}
	}
}

// warmPool opens every connection before timing and lets SQLite readers keep their snapshots during commits.
func warmPool(t testing.TB, p *workloadPool, sqlite bool) {
	t.Helper()
	if sqlite {
		// A rollback journal requires every reader to release its snapshot before a writer can commit.
		var mode string
		if err := p.DB.QueryRowContext(t.Context(), "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
			t.Fatalf("SQLite journal mode %q: %v", mode, err)
		}
	}
	for range p.Stats().MaxOpenConnections {
		conn, err := p.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if sqlite {
			if _, err := conn.ExecContext(t.Context(), "PRAGMA busy_timeout = 5000"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// measureMixed excludes connection creation and verification from the latency samples.
func measureMixed(b *testing.B, d gorm.Dialector, api string) {
	db, pool, name := workloadFixture(b, d)
	warmPool(b, pool, db.Name() == "sqlite")
	client := newWorkloadClient(b.Context(), db, pool, name, api)
	if err := client.add(); err != nil {
		b.Fatal(err)
	}
	if row, err := client.lookup(); err != nil || row.Hits != 2 {
		b.Fatal(row, err)
	}
	pool.statements.Store(0)
	pool.commits.Store(0)
	// Keep latency sampling bounded even during long benchmark runs.
	samples := make([]time.Duration, min(b.N, 65536))
	n := int64(b.N)
	writes := (n + 7) / 8
	before := pool.Stats()
	b.ReportAllocs()
	b.ResetTimer()
	runMixed(b, client, n, 2, samples)
	b.StopTimer()
	after := pool.Stats()
	checkWorkload(b, pool, name, n, writes, 1, 2+writes)
	reportTraffic(b, samples, before, after)
}

// reportTraffic keeps latency, pool waits and throughput comparable across mixed workloads.
func reportTraffic(b *testing.B, samples []time.Duration, before, after sql.DBStats) {
	n := b.N
	slices.Sort(samples)
	b.ReportMetric(float64(samples[(len(samples)-1)/2].Nanoseconds()), "p50-ns")
	b.ReportMetric(float64(samples[(95*len(samples)-1)/100].Nanoseconds()), "p95-ns")
	b.ReportMetric(float64(after.WaitCount-before.WaitCount)/float64(n), "waits/op")
	b.ReportMetric(float64((after.WaitDuration-before.WaitDuration).Nanoseconds())/float64(n), "wait-ns/op")
	b.ReportMetric(float64(n)/b.Elapsed().Seconds(), "ops/s")
}

// runMixed assigns operations by sequence number so scheduling cannot change the read/write mix.
func runMixed(t testing.TB, client workloadClient, n, initial int64, samples []time.Duration) {
	writes := (n + 7) / 8
	var next atomic.Int64
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for {
				i := next.Add(1) - 1
				if i >= n {
					return
				}
				start := time.Now()
				if i%8 == 0 {
					if err := client.add(); err != nil {
						t.Error(err)
						return
					}
				} else if row, err := client.lookup(); err != nil || row.ID != "seed" || row.Hits < initial || row.Hits > initial+writes {
					t.Error(row, err)
					return
				}
				if i < int64(len(samples)) {
					samples[i] = time.Since(start)
				}
			}
		})
	}
	workers.Wait()
}

// TestMixed verifies statement and commit budgets even when the request count is not divisible by eight.
func TestMixed(t *testing.T) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj"} {
			t.Run(d.Name()+"/"+api, func(t *testing.T) {
				db, pool, name := workloadFixture(t, d)
				warmPool(t, pool, db.Name() == "sqlite")
				runMixed(t, newWorkloadClient(t.Context(), db, pool, name, api), 65, 1, nil)
				checkWorkload(t, pool, name, 65, 9, 1, 10)
			})
		}
	}
}

// TestMixedReaderSnapshot holds a reader open while another connection commits an increment.
func TestMixedReaderSnapshot(t *testing.T) {
	db, pool, name := workloadFixture(t, sqlite.Open(":memory:"))
	warmPool(t, pool, true)
	ctx := t.Context()
	reader, err := pool.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	check := func() {
		t.Helper()
		var hits int
		if err := reader.QueryRowContext(ctx, "SELECT hits FROM "+name+" WHERE id='seed'").Scan(&hits); err != nil || hits != 1 {
			t.Fatal(hits, err)
		}
	}
	check()
	if err := newWorkloadClient(ctx, db, pool, name, "sql").add(); err != nil {
		t.Fatal(err)
	}
	check()
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkWorkload(t, pool, name, 1, 1, 1, 2)
}
