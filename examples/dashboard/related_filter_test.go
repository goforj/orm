package dashboard_test

import (
	"strings"
	"testing"

	"github.com/goforj/orm"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkRelatedFilters verifies root cardinality, owner discrimination and filtered writes.
func checkRelatedFilters(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO monitors (id,name) VALUES (1,'A'),(2,'B'),(3,'C')",
		"INSERT INTO checks VALUES (1,1,'down'),(2,1,'down'),(3,2,'up')",
		"INSERT INTO notes VALUES (1,1,'check','timeout'),(2,1,'monitor','maintenance')",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	var selects int
	if err := db.Callback().Row().After("gorm:row").Register("related:reads", func(*gorm.DB) { selects++ }); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().After("gorm:query").Register("related:counts", func(tx *gorm.DB) {
		if !tx.DryRun {
			selects++
		}
	}); err != nil {
		t.Fatal(err)
	}
	m, c, n := uptime.Monitor{}, uptime.Check{}, uptime.Note{}
	root := m.Query(db)
	active := root.WhereHas(m.WithChecks())
	total, err := active.Count(ctx)
	if err != nil || total != 2 {
		t.Fatal("count", total, err)
	}
	page, err := active.OrderBy("id").Offset(1).Limit(1).All(ctx)
	if err != nil || len(page) != 1 || page[0].ID != 2 || page[0].Checks != nil || selects != 2 {
		t.Fatal("page", page, selects, err)
	}
	failed := m.WithChecks().Where("status = ?", "down")
	if rows, err := root.WhereHasAtLeast(failed, 2).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatal("minimum", rows, err)
	}
	if rows, err := root.WhereMissing(m.WithChecks()).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 3 {
		t.Fatal("absence", rows, err)
	}
	if rows, err := root.WhereMissing(failed).All(ctx); err != nil || len(rows) != 2 {
		t.Fatal("filtered absence", rows, err)
	}
	nested := m.WithChecks(c.WithNotes().Where("body = ?", "timeout")).Where("status = ?", "down")
	if rows, err := root.WhereHas(nested).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 1 {
		t.Fatal("nested", rows, err)
	}
	if found, err := root.WhereHas(m.WithNotes().Where("body = ?", "timeout")).Exists(ctx); err != nil || found {
		t.Fatal("wrong kind", found, err)
	}
	if rows, err := n.Query(db).WhereHas(n.WithMonitor()).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 2 {
		t.Fatal("inverse kind", rows, err)
	}
	if rows, err := c.Query(db).WhereHas(c.WithMonitor().Where("name = ?", "B")).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 3 {
		t.Fatal("inverse", rows, err)
	}
	if count, err := root.WhereHas(failed).Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "attention"}); err != nil || count != 1 {
		t.Fatal("filtered update", count, err)
	}
	if count, err := root.Count(ctx); err != nil || count != 3 {
		t.Fatal("mutated base", count, err)
	}
	for _, invalid := range []uptime.MonitorQuery{
		root.WhereHas(nil), root.WhereMissing(m.WithChecks(nil)), root.WhereHasAtLeast(failed, 0),
		root.WhereHas(failed.Limit(1)), root.WhereHas(failed.OrderBy("id")), root.WhereHas(m.WithChecks(c.WithNotes().Limit(1))),
	} {
		if count, err := invalid.DeleteWhere(ctx); err == nil || count != 0 {
			t.Fatal("invalid filter allowed write", count, err)
		}
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO checks VALUES(4,3,'down')").Error; err != nil {
			return err
		}
		rows, err := m.Query(tx).Where("id = ?", 3).WhereHas(failed).All(ctx)
		if err != nil || len(rows) != 1 {
			t.Fatal("pending related row", rows, err)
		}
		return gorm.ErrInvalidTransaction
	}); err != gorm.ErrInvalidTransaction {
		t.Fatal(err)
	}
	if exists, err := root.Where("id = ?", 3).WhereHas(failed).Exists(ctx); err != nil || exists {
		t.Fatal("rolled back relation", exists, err)
	}
	// Legacy inverse bindings may hide a discriminator in a Go closure.
	legacy := orm.ParentPath[uptime.Check, int64]("Monitor", "monitor_id", uptime.Monitor.Query,
		func(row *uptime.Check) *int64 { return &row.MonitorID }, func(row *uptime.Check, owner *uptime.Monitor) { row.Monitor = owner })
	if _, err := c.Query(db).WhereHas(legacy).Count(ctx); err == nil || !strings.Contains(err.Error(), "ormgen sync") {
		t.Fatal("legacy metadata", err)
	}
	if row, err := c.Query(db).With(legacy).First(ctx); err != nil || row.Monitor == nil {
		t.Fatal("legacy preload", row, err)
	}
}
