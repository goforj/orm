package integration_test

import (
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestBatchTable pins the physical table when the last chunk needs a shorter INSERT.
func TestBatchTable(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("CREATE TEMPORARY TABLE other_checks (monitor_id BIGINT, status VARCHAR(40))"); err != nil {
				t.Fatal(err)
			}
			calls := 0
			db := orm.Open(pool, orm.Config{Dialect: dialect, Table: func(_ string, name string) (string, error) {
				calls++
				if calls == 1 {
					return name, nil
				}
				return "other_checks", nil
			}})
			rows := make([]dashboard.Check, 129)
			for i := range rows {
				rows[i].MonitorID = int64(i + 1)
			}
			if err := (dashboard.Check{}).Query(db).InsertManyWithoutIDs(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			var first, other int
			if err := pool.QueryRow("SELECT (SELECT COUNT(*) FROM checks), (SELECT COUNT(*) FROM other_checks)").Scan(&first, &other); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || first != len(rows) || other != 0 {
				t.Fatalf("resolved %d times, wrote %d rows to checks and %d to other_checks", calls, first, other)
			}
		})
	}
}
