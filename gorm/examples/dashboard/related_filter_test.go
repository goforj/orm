package dashboard_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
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
	checkSummaryProjection(t, root, &selects)
	checkDirectCorrelation(t, root)
	before := selects
	counts, err := orm.RelatedCount(ctx, root, failed)
	if err != nil || !maps.Equal(counts, map[int64]int64{1: 2, 2: 0, 3: 0}) || selects != before+1 {
		t.Fatal("counts", counts, err, selects-before)
	}
	found, err := orm.RelatedExists(ctx, root, nested)
	if err != nil || !maps.Equal(found, map[int64]bool{1: true, 2: false, 3: false}) {
		t.Fatal("exists", found, err)
	}
	sums, err := orm.RelatedSum[*int64](ctx, root, m.WithChecks(), "id")
	if err != nil || len(sums) != 3 || sums[1] == nil || *sums[1] != 3 || sums[2] == nil || *sums[2] != 3 || sums[3] != nil {
		t.Fatal("sum", sums, err)
	}
	avg, err := orm.RelatedAvg[float64](ctx, root.Where("id = ?", 1), failed, "id")
	if err != nil || !maps.Equal(avg, map[int64]float64{1: 1.5}) {
		t.Fatal("avg", avg, err)
	}
	low, err := orm.RelatedMin[int64](ctx, root.OrderByDesc("id").Offset(1).Limit(1), m.WithChecks(), "id")
	if err != nil || !maps.Equal(low, map[int64]int64{2: 3}) {
		t.Fatal("min", low, err)
	}
	high, err := orm.RelatedMax[*int64](ctx, n.Query(db), n.WithMonitor(), "id")
	if err != nil || len(high) != 2 || high[1] != nil || high[2] == nil || *high[2] != 1 || selects != before+6 {
		t.Fatal("max", high, err, selects-before)
	}
	if empty, err := orm.RelatedCount(ctx, root.Limit(0), m.WithChecks()); err != nil || len(empty) != 0 {
		t.Fatal("empty page", empty, err)
	}
	if _, err := orm.RelatedMax[int64](ctx, root, m.WithChecks(), "id"); err == nil {
		t.Fatal("NULL read as integer")
	}
	for _, column := range []string{"", "name", "id) FROM checks"} {
		if _, err := orm.RelatedSum[int64](ctx, root, failed, column); err == nil {
			t.Fatal("accepted bad column", column)
		}
	}
	if _, err := orm.RelatedCount(ctx, root, nil); err == nil {
		t.Fatal("nil path")
	}
	if _, err := orm.RelatedCount(ctx, root.WithChecks(), failed); err == nil {
		t.Fatal("ignored preload")
	}
	if _, err := orm.RelatedCount(ctx, root, failed.Limit(1)); err == nil {
		t.Fatal("ignored limit")
	}
	if _, err := orm.RelatedCount(ctx, root.OrderBy("unknown"), failed); err == nil {
		t.Fatal("ignored order")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := orm.RelatedCount(canceled, root, failed); err == nil {
		t.Fatal("ignored cancellation")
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
		type result struct{ Failures int64 }
		pending, err := orm.ProjectWith[result](ctx, m.Query(tx).WhereID(3), failed.Count("Failures"))
		if err != nil || len(pending) != 1 || pending[0].Failures != 1 {
			t.Fatal("transaction projection", pending, err)
		}
		if counts, err := orm.RelatedCount(ctx, m.Query(tx), failed); err != nil || counts[3] != 1 {
			t.Fatal("pending count", counts, err)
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

// checkSummaryProjection exercises positional scanning, root pagination and filtered child aggregates.
func checkSummaryProjection(t *testing.T, root uptime.MonitorQuery, selects *int) {
	t.Helper()
	ctx := t.Context()
	m := uptime.Monitor{}
	failed := m.WithChecks().Where("status = ?", "down")
	nested := m.WithChecks(uptime.Check{}.WithNotes().Where("body = ?", "timeout"))
	type summary struct {
		Failures int64
		Name     string
		HasNotes bool
	}
	before := *selects
	rows, err := orm.ProjectWith[summary](ctx, root.Where("id > ?", 0).OrderByDesc("id").Offset(1).Limit(2), m.WithNotes().Exists("HasNotes"), failed.Count("Failures"))
	if err != nil || len(rows) != 2 || rows[0] != (summary{Name: "B"}) || rows[1] != (summary{Name: "A", Failures: 2, HasNotes: true}) || *selects != before+1 {
		t.Fatal(rows, err, *selects-before)
	}
	type count struct{ ID, Failures int64 }
	reported, err := orm.ProjectWith[count](ctx, root.WhereID(1), nested.Count("Failures"))
	if err != nil || len(reported) != 1 || reported[0] != (count{1, 1}) {
		t.Fatal(reported, err)
	}
	page, err := orm.ProjectWith[count](ctx, root.Limit(0), failed.Count("Failures"))
	if err != nil || page == nil || len(page) != 0 {
		t.Fatal(page, err)
	}
	before = *selects
	var missing orm.Load[uptime.Monitor, int64]
	if _, err := orm.ProjectWith[count](ctx, root, missing.Count("Failures")); err == nil {
		t.Fatal("nil aggregate path accepted")
	}
	if _, err := orm.ProjectWith[count](ctx, root); err == nil {
		t.Fatal("unmapped result field accepted")
	}
	for _, invalid := range []orm.Aggregate[orm.Table[uptime.Monitor, int64], uptime.Monitor]{
		{}, failed.Count("ID"), failed.Count("unknown"), failed.Count("Failures"), failed.Max("unknown", "Failures"), failed.Sum("", "Failures"), failed.Limit(1).Count("Failures"),
	} {
		// The second expression catches repeated destinations even if the first expression is valid.
		if _, err := orm.ProjectWith[count](ctx, root, invalid, failed.Count("Failures")); err == nil {
			t.Fatal("invalid projection accepted")
		}
	}
	if _, err := orm.ProjectWith[count](ctx, root.WithChecks(), failed.Count("Failures")); err == nil {
		t.Fatal("discarded preload")
	}
	if *selects != before {
		t.Fatal("invalid projection executed SQL")
	}
}

// checkDirectCorrelation keeps disjunctions inside the child scope even when the derived table is gone.
func checkDirectCorrelation(t *testing.T, root uptime.MonitorQuery) {
	t.Helper()
	m := uptime.Monitor{}
	path := m.WithChecks().Where("checks.status = ? OR checks.id = ?", "missing", 3)
	q := root.WhereHas(path)
	query, _, err := q.RootSQL(t.Context())
	if err != nil || strings.Count(strings.ToUpper(query), "SELECT ") != 2 {
		t.Fatal(query, err)
	}
	rows, err := q.All(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ID != 2 {
		t.Fatal(rows, err)
	}
	type summary struct {
		ID     int64
		Latest *int64
	}
	projected, err := orm.ProjectWith[summary](t.Context(), root.OrderBy("id"), path.Max("id", "Latest"))
	if err != nil || len(projected) != 3 || projected[0].Latest != nil || projected[1].Latest == nil || *projected[1].Latest != 3 || projected[2].Latest != nil {
		t.Fatal(projected, err)
	}
}
