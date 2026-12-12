package dashboard_test

import (
	"context"
	"errors"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard"
	"gorm.io/gorm"
)

// checkOwnerReport exercises two independent model packages on the same connection and transaction.
func checkOwnerReport(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, sql := range []string{
		"INSERT INTO users VALUES (1,'Ada'),(2,'Grace')",
		"INSERT INTO monitors (id,name,enabled,owner_id) VALUES (1,'API',true,2),(2,'DNS',true,NULL),(3,'Web',true,1),(4,'Mail',true,2),(5,'Old',false,1),(6,'Up',true,1)",
		"INSERT INTO checks VALUES (1,6,'down'),(2,1,'down'),(3,2,'down'),(4,3,'down'),(5,4,'down'),(6,5,'down'),(7,1,'down'),(8,1,'up'),(9,6,'up')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	reads := 0
	if err := db.Callback().Row().After("gorm:row").Register("owners:reads", func(*gorm.DB) { reads++ }); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	groups, err := dashboard.FailuresByOwner(ctx, db, 1)
	if err != nil || len(groups) != 3 || reads != 3 {
		t.Fatal(groups, err, reads)
	}
	if groups[0].Owner == nil || groups[0].Owner.Name != "Grace" || groups[1].Owner != nil || groups[2].Owner == nil || groups[2].Owner.Name != "Ada" {
		t.Fatal("owner order", groups)
	}
	for i, want := range [][]int64{{7, 5}, {3}, {4}} {
		if len(groups[i].Monitors) != len(want) {
			t.Fatal(groups[i])
		}
		for j, id := range want {
			m := groups[i].Monitors[j]
			if len(m.Checks) != 1 || m.Checks[0].ID != id || m.Checks[0].MonitorID != m.ID {
				t.Fatal("wrong failure", m)
			}
		}
	}
	if reads != 3 {
		t.Fatal("traversal issued SQL", reads)
	}
	reads = 0
	if empty, err := dashboard.FailuresByOwner(ctx, db, 7); err != nil || empty == nil || len(empty) != 0 || reads != 1 {
		t.Fatal("empty report", empty, err, reads)
	}
	rollback := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE users SET name='Temporary' WHERE id=2").Error; err != nil {
			return err
		}
		inside, err := dashboard.FailuresByOwner(ctx, tx, 6)
		if err != nil || len(inside) != 1 || inside[0].Owner == nil || inside[0].Owner.Name != "Temporary" {
			t.Fatal("report transaction", inside, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	page, err := dashboard.Monitors(ctx, db, 1)
	if err != nil || len(page) != 1 || page[0].Owner == nil || page[0].Owner.Name != "Grace" || len(page[0].Monitor.Checks) != 3 {
		t.Fatal("dashboard history", page, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if result, err := dashboard.FailuresByOwner(canceled, db, 0); !errors.Is(err, context.Canceled) || result != nil {
		t.Fatal(result, err)
	}
	for _, sql := range []string{
		"INSERT INTO users WITH RECURSIVE n(id) AS (SELECT 10 UNION ALL SELECT id+1 FROM n WHERE id < 309) SELECT id,'Owner' FROM n",
		"INSERT INTO monitors (id,name,owner_id) SELECT id,'Service',id FROM users WHERE id >= 10",
		"INSERT INTO checks SELECT id,id,'down' FROM monitors WHERE id>=10",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	reads = 0
	groups, err = dashboard.FailuresByOwner(ctx, db, 9)
	// The ranked checks use two batches. The owner lookup needs a second batch only on SQLite.
	wantReads := 4
	if db.Name() == "sqlite" {
		wantReads = 5
	}
	if err != nil || len(groups) != 300 || reads != wantReads {
		t.Fatal("chunked report", len(groups), reads, err)
	}
	for i, g := range groups {
		if g.Owner == nil || g.Owner.ID != int64(i+10) || len(g.Monitors) != 1 {
			t.Fatal("wrong group", i, g)
		}
		m := g.Monitors[0]
		if m.ID != g.Owner.ID || len(m.Checks) != 1 || m.Checks[0].ID != g.Owner.ID {
			t.Fatal("wrong monitor or check", i, m)
		}
	}
	t.Logf("%d owners, monitors and latest failures in %d reads", len(groups), reads)
}
