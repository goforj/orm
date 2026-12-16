package integration_test

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// storedMonitors bypasses the ORM so matching errors in readers and writers cannot hide a changed neighbor.
func storedMonitors(t *testing.T, pool *sql.DB) map[string]dashboard.Monitor {
	t.Helper()
	rows, err := pool.QueryContext(t.Context(), "SELECT id,name,enabled,last_status,owner_id FROM monitors")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := make(map[string]dashboard.Monitor)
	for rows.Next() {
		var row dashboard.Monitor
		if err := rows.Scan(&row.ID, &row.Name, &row.Enabled, &row.LastStatus, &row.OwnerID); err != nil {
			t.Fatal(err)
		}
		got[row.Name] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestMonitorStateSequence replays mixed writes and checks every physical row after each step.
func TestMonitorStateSequence(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		const seed = 105
		rng := rand.New(rand.NewPCG(seed, 1))
		ctx := t.Context()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		q := db.Query[dashboard.Monitor]()
		m := dashboard.Monitors
		want := make(map[string]dashboard.Monitor)
		rollback := errors.New("cancel update")
		for step := range 64 {
			name := fmt.Sprintf("monitor-%d", rng.IntN(5))
			row, exists := want[name]
			op := "insert"
			var err error
			if !exists {
				row = dashboard.Monitor{Name: name, LastStatus: "new"}
				err = q.Insert(ctx, &row)
				if row.ID == 0 && err == nil {
					t.Fatalf("seed %d step %d missing generated key", seed, step)
				}
				want[name] = row
			} else {
				switch rng.IntN(6) {
				case 0:
					op = "save"
					row.Enabled = !row.Enabled
					row.LastStatus = ""
					want[name] = row
					err = q.Save(ctx, &row)
				case 1:
					op = "set owner"
					owner := int64(rng.IntN(3))
					row.OwnerID = &owner
					want[name] = row
					err = q.UpdateOne(ctx, row.ID, m.OwnerID.Set(owner))
				case 2:
					op = "clear owner"
					row.OwnerID = nil
					want[name] = row
					err = q.UpdateOne(ctx, row.ID, m.OwnerID.SetNull())
				case 3:
					op = "rollback"
					err = db.Transaction(ctx, func(tx orm.DB) error {
						if err := tx.Query[dashboard.Monitor]().DeleteRecord(ctx, &row); err != nil {
							return err
						}
						return rollback
					})
					if !errors.Is(err, rollback) {
						t.Fatalf("seed %d step %d expected rollback, got %v", seed, step, err)
					}
					err = nil
				case 4:
					op = "upsert enabled"
					row.Enabled = !row.Enabled
					want[name] = row
					err = q.OnConflict(m.Name).Replace(m.Enabled).Upsert(ctx, []dashboard.Monitor{{Name: name, Enabled: row.Enabled, LastStatus: "ignored"}})
				case 5:
					op = "delete"
					delete(want, name)
					err = q.DeleteRecord(ctx, &row)
				}
			}
			if err != nil {
				t.Fatalf("seed %d step %d %s %s: %v", seed, step, op, name, err)
			}
			if got := storedMonitors(t, pool); !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d step %d %s %s: stored %+v, want %+v", seed, step, op, name, got, want)
			}
		}
	})
}
