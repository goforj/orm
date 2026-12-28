package integration_test

import (
	"context"
	"fmt"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// inverseKeyFixture uses real SQLite rows with grouped, shared foreign keys.
func inverseKeyFixture(t testing.TB, distinct int) dashboard.CheckQuery {
	t.Helper()
	return inverseKeyQueryFixture(t, distinct, false).WithMonitor()
}

// inverseKeyQueryFixture varies key order while sharing the same SQLite rows.
func inverseKeyQueryFixture(t testing.TB, distinct int, interleaved bool) dashboard.CheckQuery {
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
		key := i * distinct / 500
		if interleaved {
			key = i % distinct
		}
		if _, err := tx.Exec("INSERT INTO checks VALUES(?, ?, 'ok')", 1000+i, 1000+key); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite}))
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

// TestInverseInterleavedKeys checks filtered and limited loads across repeated targets.
func TestInverseInterleavedKeys(t *testing.T) {
	query := inverseKeyQueryFixture(t, 17, true).OrderBy("id")
	monitor := dashboard.Check{}.WithMonitor().OrderByDesc("id")
	for _, test := range []struct {
		name     string
		path     orm.Path[dashboard.Check, dashboard.Monitor]
		firstKey int64
	}{
		{"all", monitor, 1000},
		{"filtered", monitor.Where("id >= ?", 1008), 1008},
		{"limited", monitor.Limit(1), 1000},
		{"filtered-limited", monitor.Where("id >= ?", 1008).Limit(1), 1008},
		{"absent", monitor.Where("id >= ?", 1017), 1017},
		{"zero-limit", monitor.Limit(0), 1017},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows, err := query.With(test.path).All(t.Context())
			if err != nil || len(rows) != 500 {
				t.Fatal(len(rows), err)
			}
			for i, row := range rows {
				key := int64(1000 + i%17)
				if row.ID != int64(1000+i) || row.MonitorID != key {
					t.Fatalf("row %d: %+v", i, row)
				}
				if key < test.firstKey {
					if row.Monitor != nil {
						t.Fatalf("row %d: unexpected monitor %+v", i, row.Monitor)
					}
				} else if row.Monitor == nil || row.Monitor.ID != key || row.Monitor.Name != fmt.Sprint("monitor-", key-1000) {
					t.Fatalf("row %d: monitor %+v for key %d", i, row.Monitor, key)
				}
			}
		})
	}
}

// BenchmarkSQLiteInverseKeys includes the root list and complete inverse hydration.
func BenchmarkSQLiteInverseKeys(b *testing.B) {
	for _, tc := range []struct {
		name        string
		distinct    int
		interleaved bool
	}{
		{"1", 1, false},
		{"8", 8, false},
		{"500", 500, false},
		{"mixed-17", 17, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			query := inverseKeyQueryFixture(b, tc.distinct, tc.interleaved).WithMonitor()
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

// inverseMatch records hook calls on individual targets of a non-unique relationship.
type inverseMatch struct {
	ID, MonitorID int64
	visits        int
}

// AfterFind makes missing or duplicated lifecycle calls observable on the attached rows.
func (m *inverseMatch) AfterFind(context.Context, orm.DB) error {
	m.visits++
	return nil
}

// TestInverseMultipleMatches checks that the initial capacity never limits a custom path.
func TestInverseMultipleMatches(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("INSERT INTO monitors VALUES (10,'a',true,'up',NULL),(11,'b',true,'up',NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("INSERT INTO checks VALUES (21,10,'ok'),(22,11,'ok'),(23,10,'ok'),(24,11,'ok'),(25,10,'ok')"); err != nil {
		t.Fatal(err)
	}
	type owner struct {
		ID   int64
		rows []inverseMatch
	}
	source := orm.Model[owner]{Name: "monitors", Columns: []string{"id"}, Bind: func(o *owner, d []any) { d[0] = &o.ID }}
	target := orm.Model[inverseMatch]{Name: "checks", Columns: []string{"id", "monitor_id"}, Bind: func(m *inverseMatch, d []any) { d[0], d[1] = &m.ID, &m.MonitorID }}
	path := orm.Related(&target, "monitor_id", func(o *owner) *int64 { return &o.ID }, func(m *inverseMatch) *int64 { return &m.MonitorID }, func(o *owner, rows []inverseMatch) { o.rows = rows }).OnOwner("id", "", "").OrderByDesc("id")
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	owners, err := source.Query(db).With(path).Where("id >= ?", 10).OrderBy("id").All(t.Context())
	if err != nil || len(owners) != 2 {
		t.Fatal(owners, err)
	}
	for i, want := range [][]int64{{25, 23, 21}, {24, 22}} {
		rows := owners[i].rows
		if len(rows) != len(want) {
			t.Fatalf("owner %d got %v", owners[i].ID, rows)
		}
		for j, id := range want {
			if rows[j].ID != id || rows[j].MonitorID != owners[i].ID || rows[j].visits != 1 {
				t.Fatalf("owner %d got %v", owners[i].ID, rows[j])
			}
		}
	}
}
