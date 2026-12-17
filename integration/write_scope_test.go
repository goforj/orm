package integration_test

import (
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestRecordTable proves that the row checked before a write is the one actually changed.
func TestRecordTable(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			for _, table := range []string{"first_checks", "other_checks"} {
				if _, err := pool.Exec("CREATE TEMPORARY TABLE " + table + " (id BIGINT PRIMARY KEY, monitor_id BIGINT, status VARCHAR(40))"); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec("INSERT INTO " + table + " VALUES (1,1,'original')"); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			db := orm.Open(pool, orm.Config{Dialect: dialect, Table: func(_, _ string) (string, error) {
				calls++
				if calls == 1 {
					return "first_checks", nil
				}
				return "other_checks", nil
			}})
			ctx := t.Context()
			q := db.Query[dashboard.Check]()
			row := dashboard.Check{ID: 1, MonitorID: 1, Status: "saved"}
			check := func(want string) {
				t.Helper()
				var first, other string
				if err := pool.QueryRow("SELECT COALESCE((SELECT status FROM first_checks), 'gone'), (SELECT status FROM other_checks)").Scan(&first, &other); err != nil {
					t.Fatal(err)
				}
				if calls != 1 || first != want || other != "original" {
					t.Fatalf("resolved %d times, first=%q, other=%q, expected %q on first only", calls, first, other, want)
				}
				calls = 0
			}
			if err := q.Save(ctx, &row); err != nil {
				t.Fatal(err)
			}
			check("saved")
			if err := q.UpdateOne(ctx, row.ID, dashboard.Checks().Status.Set("updated")); err != nil {
				t.Fatal(err)
			}
			check("updated")
			if err := q.DeleteRecord(ctx, &row); err != nil {
				t.Fatal(err)
			}
			check("gone")
		})
	}
}

// retainedChange models an application change that owns and reuses its assignment slices.
type retainedChange struct {
	names  []string
	values []any
}

// Assignments lends the same storage to every execution.
func (c retainedChange) Assignments(_ *dashboard.Check) ([]string, []any) {
	return c.names, c.values
}

// TestRetainedChange guards against replacing an increment with its bound parameter on reuse.
func TestRetainedChange(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		q := db.Query[dashboard.Check]()
		ctx := t.Context()
		row := dashboard.Check{MonitorID: 10}
		if err := q.Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		names, values := dashboard.Checks().Status.Set("done").And(dashboard.Checks().MonitorID.Add(2)).Assignments(nil)
		change := retainedChange{names, values}
		for _, want := range []int64{12, 14} {
			if err := q.UpdateOne(ctx, row.ID, change); err != nil {
				t.Fatal(err)
			}
			got, err := q.ByID(ctx, row.ID)
			if err != nil || got.MonitorID != want || got.Status != "done" {
				t.Fatal(got, err)
			}
		}
		for _, v := range values {
			if _, ok := v.(orm.Assignment[dashboard.Check]); !ok {
				t.Fatalf("mutated caller's assignment to %T", v)
			}
		}
	})
}
