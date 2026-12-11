package dashboard_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/goforj/orm"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkUpdateEach verifies distinct assignments, tenant scope and rollback across a chunk boundary.
func checkUpdateEach(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	if err := db.Exec("INSERT INTO users VALUES (1,'North'),(2,'South')").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO monitors (name,last_status,owner_id) VALUES ('API','up',1),('DNS','down',1),('Mail','up',2)").Error; err != nil {
		t.Fatal(err)
	}
	q := uptime.Monitor{}.Query(db)
	changes := map[int64]uptime.MonitorMaintenanceUpdate{
		1:   {},
		2:   {MonitorStatusUpdate: uptime.MonitorStatusUpdate{LastStatus: "don't retry ?"}, Enabled: true},
		3:   {},
		404: {},
	}
	writes, failAt := 0, 0
	rejected := errors.New("reject update chunk")
	if err := db.Callback().Update().Before("gorm:update").Register("each:count", func(tx *gorm.DB) {
		writes++
		if writes == failAt {
			tx.AddError(rejected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	n, err := orm.UpdateEach(ctx, q.Where("owner_id = ?", 1), changes)
	if err != nil || n != 2 || writes != 1 {
		t.Fatal(n, err, writes)
	}
	rows, err := q.All(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatal("missing ID inserted", rows, err)
	}
	if rows[0].Enabled || rows[0].LastStatus != "" || rows[0].OwnerID != nil {
		t.Fatal("zero values", rows[0])
	}
	if !rows[1].Enabled || rows[1].LastStatus != "don't retry ?" || rows[1].OwnerID != nil {
		t.Fatal("bound values", rows[1])
	}
	if rows[2].LastStatus != "up" || rows[2].OwnerID == nil || *rows[2].OwnerID != 2 {
		t.Fatal("other owner", rows[2])
	}
	empty := map[int64]uptime.MonitorStatusUpdate{}
	if n, err := orm.UpdateEach(ctx, q, empty); err != nil || n != 0 || writes != 1 {
		t.Fatal("empty", n, err, writes)
	}
	if _, err := orm.UpdateEach(ctx, q.WhereHas(nil), empty); err == nil {
		t.Fatal("ignored invalid predicate")
	}
	for _, invalid := range []uptime.MonitorQuery{q.Limit(1), q.Offset(1), q.OrderBy("id"), q.WithChecks(), q.WhereHas(nil)} {
		if n, err := orm.UpdateEach(ctx, invalid, changes); err == nil || n != 0 {
			t.Fatal("invalid scope", n, err)
		}
	}
	if _, err := orm.UpdateEach(ctx, q, map[int64]*uptime.MonitorStatusUpdate{1: nil}); err == nil {
		t.Fatal("nil change")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := orm.UpdateEach(canceled, q, changes); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled update", err)
	}
	if writes != 1 {
		t.Fatal("unexpected write", writes)
	}
	monitors := make([]uptime.Monitor, 130)
	if err := q.InsertMany(ctx, monitors); err != nil {
		t.Fatal(err)
	}
	edits := make(map[int64]uptime.MonitorStatusUpdate)
	for _, m := range monitors {
		edits[m.ID] = uptime.MonitorStatusUpdate{LastStatus: fmt.Sprint(m.ID)}
	}
	failAt = writes + 2
	err = db.Session(&gorm.Session{DisableNestedTransaction: true}).Transaction(func(tx *gorm.DB) error {
		root := uptime.Monitor{}.Query(tx)
		if n, err := orm.UpdateEach(ctx, root, edits); !errors.Is(err, rejected) || n != 0 {
			t.Fatal("later chunk", n, err)
		}
		_, err := root.WhereID(3).Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "kept"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := q.Where("id > 3 AND last_status <> ?", "").Count(ctx); err != nil || count != 0 {
		t.Fatal("partial edits", count, err)
	}
	if m, err := q.ByID(ctx, 3); err != nil || m.LastStatus != "kept" {
		t.Fatal("caller commit", m, err)
	}
	writes, failAt = 0, 0
	if n, err := orm.UpdateEach(ctx, q, edits); err != nil || n != 130 || writes != 2 {
		t.Fatal("chunk count", n, err, writes)
	}
	saved, err := q.Where("id > ?", 3).All(ctx)
	if err != nil || len(saved) != 130 {
		t.Fatal(len(saved), err)
	}
	for _, m := range saved {
		if m.LastStatus != edits[m.ID].LastStatus {
			t.Fatal("wrong assignment", m)
		}
	}
}
