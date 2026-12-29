package integration_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// scratchProjectionHook records the completed row observed by its callback.
type scratchProjectionHook struct {
	ID   int64
	Name string
}

// projectionReceivers tracks hooks without adding non-scalar fields to the projection.
type projectionReceivers struct{}

// AfterFind verifies callbacks can retain their final result row.
func (r *scratchProjectionHook) AfterFind(ctx context.Context, _ orm.DB) error {
	receivers := ctx.Value(projectionReceivers{}).(*[]*scratchProjectionHook)
	*receivers = append(*receivers, r)
	return nil
}

// scratchProjectionScanner retains its receiver to detect decoder reuse.
type scratchProjectionScanner struct {
	value int64
	self  *scratchProjectionScanner
}

// Scan retains the original scanner receiver after standard integer conversion.
func (r *scratchProjectionScanner) Scan(value any) error {
	var n sql.NullInt64
	if err := n.Scan(value); err != nil {
		return err
	}
	r.value, r.self = n.Int64, r
	return nil
}

// TestProjectionScratchOwnership covers growing scalar results, hooks and custom scanner fallback.
func TestProjectionScratchOwnership(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec(`CREATE TEMPORARY TABLE scratch_projection(id INTEGER PRIMARY KEY, name TEXT);
        WITH RECURSIVE ids(id) AS (SELECT 1 UNION ALL SELECT id+1 FROM ids WHERE id<513)
        INSERT INTO scratch_projection SELECT id, printf('row-%d',id) FROM ids`); err != nil {
		t.Fatal(err)
	}
	model := orm.Model[int]{Name: "scratch_projection", Columns: []string{"id", "name"}}
	query := model.Query(orm.Open(pool, orm.Config{Dialect: orm.SQLite})).OrderBy("id")
	for _, limit := range []int{0, 1, 20, 255, 256, 257, 513} {
		type scalar struct {
			ID   int64
			Name string
		}
		rows, err := orm.ProjectWith[scalar](t.Context(), query.Limit(limit))
		if err != nil || rows == nil || len(rows) != limit {
			t.Fatal(limit, len(rows), err)
		}
		for i, row := range rows {
			if row.ID != int64(i+1) || row.Name != fmt.Sprintf("row-%d", i+1) {
				t.Fatal(limit, i, row)
			}
		}
		for _, row := range rows[len(rows):cap(rows)] {
			if row != (scalar{}) {
				t.Fatalf("limit %d retained an unused row: %+v", limit, row)
			}
		}
	}
	type wide struct {
		ID      int64
		padding [65536]byte
	}
	wideRows, err := orm.ProjectWith[wide](t.Context(), query.Limit(1))
	if err != nil || len(wideRows) != 1 || cap(wideRows) != 1 || wideRows[0].ID != 1 {
		t.Fatal(len(wideRows), cap(wideRows), err)
	}
	var receivers []*scratchProjectionHook
	ctx := context.WithValue(t.Context(), projectionReceivers{}, &receivers)
	rows, err := orm.ProjectWith[scratchProjectionHook](ctx, query)
	if err != nil || len(rows) != 513 || len(receivers) != len(rows) {
		t.Fatal(len(rows), len(receivers), err)
	}
	for i := range rows {
		if rows[i].ID != int64(i+1) || receivers[i] != &rows[i] {
			t.Fatalf("hook row %d: %+v", i, rows[i])
		}
	}
	type scanned struct{ ID scratchProjectionScanner }
	scannedRows, err := orm.ProjectWith[scanned](t.Context(), query)
	if err != nil || len(scannedRows) != 513 {
		t.Fatal(len(scannedRows), err)
	}
	seen := make(map[*scratchProjectionScanner]bool)
	for i := range scannedRows {
		v := scannedRows[i].ID
		if v.value != int64(i+1) || v.self == nil || v.self.value != v.value || seen[v.self] {
			t.Fatalf("scanner row %d: %+v", i, v)
		}
		seen[v.self] = true
	}
	empty, err := orm.ProjectWith[scratchProjectionHook](ctx, query.Where("id < ?", 0))
	if err != nil || empty == nil || len(empty) != 0 || cap(empty) != 0 {
		t.Fatal(empty, err)
	}
}

// TestProjectionGrowthWithCalculations keeps projected fields in SQL order as the result grows.
func TestProjectionGrowthWithCalculations(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool := poolFor(t, dialect)
		type summary struct {
			Failures int64
			Name     string
			ID       int64
		}
		var monitors, checks []string
		var want []summary
		for id := int64(1); id <= 257; id++ {
			name := fmt.Sprintf("monitor-%d", id)
			monitors = append(monitors, fmt.Sprintf("(%d,'%s',true)", id, name))
			if id%2 != 0 {
				checks = append(checks, fmt.Sprintf("(%d,%d,'down')", id, id))
			}
			want = append(want, summary{Failures: id % 2, Name: name, ID: id})
		}
		for _, text := range []string{
			"INSERT INTO monitors(id,name,enabled) VALUES " + strings.Join(monitors, ","),
			"INSERT INTO checks(id,monitor_id,status) VALUES " + strings.Join(checks, ","),
		} {
			if _, err := pool.ExecContext(t.Context(), text); err != nil {
				t.Fatal(err)
			}
		}
		m := dashboard.Monitor{}
		page := m.Query(orm.Open(pool, orm.Config{Dialect: dialect})).OrderBy("id").Limit(len(want))
		down := m.WithChecks().Where("status = ?", "down")
		got, err := orm.ProjectWith[summary](t.Context(), page, down.Count("Failures"))
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("ProjectWith returned %d rows, error %v, expected alternating counts", len(got), err)
		}
		var sample summary
		got, err = page.Report(&sample).WithCount(down, &sample.Failures).All(t.Context())
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("Report returned %d rows, error %v, expected alternating counts", len(got), err)
		}
	})
}
