package integration_test

import (
	"errors"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestSelectorSession checks that a selector can cross sessions while the query stays in the transaction.
func TestSelectorSession(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		local := dashboard.Monitors()
		local.Name = local.LastStatus
		if dashboard.Monitors().Name != (dashboard.Monitor{}).Columns().Name || dashboard.Monitors().Name == local.Name {
			t.Fatal("changing a local copy redirected the shared name selector")
		}
		ctx := t.Context()
		pool := poolFor(t, dialect)
		db := orm.Open(pool, orm.Config{Dialect: dialect})
		if _, err := pool.Exec(`INSERT INTO monitors VALUES (1,'production-a',true,'up',9),(2,'production-b',true,'down',10),(3,'test',true,'up',NULL)`); err != nil {
			t.Fatal(err)
		}
		enabled := dashboard.Monitors().Enabled.Eq(true)
		rollback := errors.New("rollback")
		err := db.Transaction(ctx, func(tx orm.DB) error {
			n, err := tx.Query[dashboard.Monitor]().WhereIDs([]int64{1}).
				Select(dashboard.Monitors().Enabled, dashboard.Monitors().OwnerID).
				Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil})
			if err != nil || n != 1 {
				t.Fatal(n, err)
			}
			first, err := tx.Query[dashboard.Monitor]().ByID(ctx, 1)
			if err != nil || first.Enabled || first.OwnerID != nil || first.Name != "production-a" || first.LastStatus != "up" {
				t.Fatal(first, err)
			}
			rows, err := tx.Query[dashboard.Monitor]().Filter(enabled, dashboard.Monitors().Name.Like("production-%")).
				Sort(dashboard.Monitors().ID.Desc()).WithChecks().All(ctx)
			if err != nil || len(rows) != 1 || rows[0].ID != 2 || rows[0].OwnerID == nil || *rows[0].OwnerID != 10 {
				t.Fatal(rows, err)
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		rows, err := db.Query[dashboard.Monitor]().Filter(enabled).Sort(dashboard.Monitors().ID.Asc()).All(ctx)
		if err != nil || len(rows) != 3 || rows[0].OwnerID == nil || *rows[0].OwnerID != 9 {
			t.Fatal(rows, err)
		}
	})
}
