package integration_test

import (
	"fmt"
	"reflect"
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

// TestBatchGeneratedIDs checks the input-to-key mapping and rollback across a chunk boundary.
func TestBatchGeneratedIDs(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			rows := make([]dashboard.Monitor, 129)
			for i := range rows {
				rows[i].Name = fmt.Sprintf("monitor-%03d", len(rows)-i)
				if i%2 == 0 {
					rows[i].OwnerID = new(int64(i))
				}
			}
			err := db.Transaction(ctx, func(tx orm.DB) error {
				q := tx.Query[dashboard.Monitor]()
				if err := q.Insert(ctx, &dashboard.Monitor{Name: "existing"}); err != nil {
					return err
				}
				rows[128].Name = "existing"
				if err := q.InsertMany(ctx, rows); err == nil {
					return fmt.Errorf("accepted a duplicate in the last chunk")
				}
				for i, row := range rows {
					if row.ID != 0 {
						return fmt.Errorf("published key %d for row %d after failure", row.ID, i)
					}
				}
				if n, err := q.Count(ctx); err != nil || n != 1 {
					return fmt.Errorf("expected only the original monitor after rollback, got %d with error %v", n, err)
				}
				rows[128].Name = "retry"
				return q.InsertMany(ctx, rows)
			})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := db.Query[dashboard.Monitor]().All(ctx)
			if err != nil || len(stored) != len(rows)+1 {
				t.Fatal(len(stored), err)
			}
			byID := make(map[int64]dashboard.Monitor, len(stored))
			for _, row := range stored {
				byID[row.ID] = row
			}
			for i, row := range rows {
				if got := byID[row.ID]; row.ID == 0 || got.Name != row.Name || !reflect.DeepEqual(got.OwnerID, row.OwnerID) {
					t.Fatalf("input %d with key %d: got %+v, want %+v", i, row.ID, got, row)
				}
				delete(byID, row.ID)
			}
			for _, row := range byID {
				if row.Name != "existing" {
					t.Fatalf("unexpected remaining monitor %+v", row)
				}
			}
		})
	}
}
