package integration_test

import (
	"fmt"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// inverseKeyFixture uses real SQLite rows with grouped, shared foreign keys.
func inverseKeyFixture(t testing.TB, distinct int) dashboard.CheckQuery {
	t.Helper()
	pool := poolFor(t, orm.SQLite)
	tx, err := pool.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range distinct {
		if _, err := tx.Exec("INSERT INTO monitors VALUES(?, ?, true, 'up', NULL)", 1000+i, fmt.Sprint("monitor-", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 500 {
		if _, err := tx.Exec("INSERT INTO checks VALUES(?, ?, 'ok')", 1000+i, 1000+i*distinct/500); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).WithMonitor()
}

// TestInverseSharedKeys checks every association after a real SQLite inverse load.
func TestInverseSharedKeys(t *testing.T) {
	for _, distinct := range []int{1, 8, 500} {
		t.Run(fmt.Sprint(distinct), func(t *testing.T) {
			rows, err := inverseKeyFixture(t, distinct).All(t.Context())
			if err != nil || len(rows) != 500 {
				t.Fatal(len(rows), err)
			}
			for _, row := range rows {
				if row.Monitor == nil || row.Monitor.ID != row.MonitorID || row.Monitor.Name != fmt.Sprint("monitor-", row.MonitorID-1000) {
					t.Fatal(row)
				}
			}
		})
	}
}

// BenchmarkSQLiteInverseKeys includes the root list and complete inverse hydration.
func BenchmarkSQLiteInverseKeys(b *testing.B) {
	for _, distinct := range []int{1, 8, 500} {
		b.Run(fmt.Sprint(distinct), func(b *testing.B) {
			query := inverseKeyFixture(b, distinct)
			b.ReportAllocs()
			for b.Loop() {
				rows, err := query.All(b.Context())
				if err != nil || len(rows) != 500 || rows[499].Monitor == nil || rows[499].Monitor.ID != rows[499].MonitorID {
					b.Fatal(len(rows), err)
				}
			}
		})
	}
}
