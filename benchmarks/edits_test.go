package benchmarks

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm"
	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// monitorEdits alternates between status-only, assignment-only and combined edits.
// The first plan changes every target even on drivers that count only changed rows.
func monitorEdits(size int, assignOwner bool) map[int64]uptime.MonitorEditUpdate {
	edits := make(map[int64]uptime.MonitorEditUpdate, size)
	for id := int64(1); id <= int64(size); id++ {
		var edit uptime.MonitorEditUpdate
		if id%3 != 1 {
			edit.MonitorStatusUpdate = &uptime.MonitorStatusUpdate{LastStatus: fmt.Sprintf("%d-%t", id, assignOwner)}
		}
		if id%3 != 2 {
			edit.Assignment = &uptime.Assignment{Enabled: assignOwner}
			if assignOwner {
				owner := id + seedRows
				edit.OwnerID = &owner
			}
		}
		edits[id] = edit
	}
	return edits
}

// editStatement supplies the same parameterized CASE expressions to GORM Exec and database/sql.
func editStatement(edits map[int64]uptime.MonitorEditUpdate) (string, []any) {
	var enabled, owner, status, ids []any
	for id, e := range edits {
		ids = append(ids, id)
		if e.Assignment != nil {
			enabled = append(enabled, id, e.Enabled)
			owner = append(owner, id, e.OwnerID)
		}
		if e.MonitorStatusUpdate != nil {
			status = append(status, id, e.LastStatus)
		}
	}
	var sets []string
	var args []any
	add := func(column string, pairs []any) {
		if len(pairs) == 0 {
			return
		}
		sets = append(sets, column+" = CASE id "+strings.Repeat("WHEN ? THEN ? ", len(pairs)/2)+"ELSE "+column+" END")
		args = append(args, pairs...)
	}
	add("enabled", enabled)
	add("last_status", status)
	add("owner_id", owner)
	return "UPDATE monitors SET " + strings.Join(sets, ",") + " WHERE id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")", append(args, ids...)
}

// applyEdits includes statement construction and one nested transaction in every comparison.
func applyEdits(db *gorm.DB, api string, edits map[int64]uptime.MonitorEditUpdate) (int64, error) {
	ctx := db.Statement.Context
	if api == "goforj" {
		return orm.UpdateEach(ctx, uptime.Monitor{}.Query(db), edits)
	}
	var affected int64
	err := db.Transaction(func(tx *gorm.DB) error {
		query, args := editStatement(edits)
		if api == "gorm" {
			result := tx.Exec(query, args...)
			affected = result.RowsAffected
			return result.Error
		}
		result, err := tx.Statement.ConnPool.ExecContext(ctx, bindSQL(query, tx.Name() == "postgres"), args...)
		if err != nil {
			return err
		}
		affected, err = result.RowsAffected()
		return err
	})
	return affected, err
}

// checkEdits verifies omitted columns and untouched neighbors as well as explicit NULL and false.
func checkEdits(t testing.TB, db *gorm.DB, edits map[int64]uptime.MonitorEditUpdate) {
	t.Helper()
	var rows []monitor
	if err := db.Order("id").Find(&rows).Error; err != nil || len(rows) != seedRows {
		t.Fatal(len(rows), err)
	}
	for _, r := range rows {
		e := edits[r.ID]
		status := "ready"
		if e.MonitorStatusUpdate != nil {
			status = e.LastStatus
		}
		enabled, owner := true, &r.ID
		if e.Assignment != nil {
			enabled, owner = e.Enabled, e.OwnerID
		}
		if r.LastStatus != status || r.Enabled != enabled || (r.OwnerID == nil) != (owner == nil) || (owner != nil && *r.OwnerID != *owner) {
			t.Fatal(r, e)
		}
	}
}

// TestMonitorEdits runs both input shapes even when benchmarks are disabled.
func TestMonitorEdits(t *testing.T) {
	for _, d := range databaseDialects() {
		for _, api := range []string{"sql", "gorm", "goforj"} {
			t.Run(d.Name()+"/"+api, func(t *testing.T) {
				db := writeFixture(t, d).WithContext(t.Context())
				for _, assignOwner := range []bool{false, true} {
					edits := monitorEdits(batchSize, assignOwner)
					if n, err := applyEdits(db, api, edits); err != nil || n != batchSize {
						t.Fatal(n, err)
					}
					checkEdits(t, db, edits)
				}
			})
		}
	}
}

// BenchmarkMonitorEdits measures sparse edits with an identical change set across clients.
func BenchmarkMonitorEdits(b *testing.B) {
	for _, d := range databaseDialects() {
		for _, size := range []int{1, batchSize, seedRows} {
			for _, api := range []string{"sql", "gorm", "goforj"} {
				b.Run(fmt.Sprintf("%s/%d/%s", d.Name(), size, api), func(b *testing.B) {
					db := writeFixture(b, d).WithContext(b.Context())
					plans := [2]map[int64]uptime.MonitorEditUpdate{monitorEdits(size, false), monitorEdits(size, true)}
					i := 0
					b.ReportAllocs()
					for b.Loop() {
						if n, err := applyEdits(db, api, plans[i]); err != nil || n != int64(size) {
							b.Fatal(n, err)
						}
						i = 1 - i
					}
					checkEdits(b, db, plans[1-i])
				})
			}
		}
	}
}
