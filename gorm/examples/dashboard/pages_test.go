package dashboard_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard/uptime"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// checkPages compares both pagination styles against the database's own sort and NULL placement.
func checkPages(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	for _, sql := range []string{
		"INSERT INTO users VALUES (1,'North'),(2,'South')",
		"INSERT INTO monitors (id,name,owner_id,enabled) VALUES (1,'B',NULL,true),(2,'A',1,true),(3,'A',1,true),(4,'A',NULL,true),(5,'C',2,true),(6,'C',1,true),(7,'B',1,false)",
		"INSERT INTO checks SELECT id,id,'ok' FROM monitors",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	checkDeferredPages(t, db)
	var reads, counts, children int
	observe := func(tx *gorm.DB) {
		reads++
		sql := strings.ToLower(tx.Statement.SQL.String())
		if strings.Contains(sql, "count(") {
			counts++
		}
		if strings.Contains(sql, "checks") {
			children += len(tx.Statement.Vars)
		}
	}
	if err := db.Callback().Row().After("gorm:row").Register("pages:rows", observe); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Query().After("gorm:query").Register("pages:count", observe); err != nil {
		t.Fatal(err)
	}
	root := uptime.Monitor{}.Query(db).Where("enabled = ?", true)
	for _, q := range []uptime.MonitorQuery{
		root.OrderBy("owner_id").OrderByDesc("name"),
		root.OrderByDesc("owner_id").OrderBy("name"),
		root.OrderBy("name").OrderByDesc("id"),
		root.Where("id < ?", 0),
	} {
		q = q.WithChecks()
		want, err := q.All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{1, 2, 4, 6, 7} {
			page := q.Limit(size)
			var last *uptime.Monitor
			for offset := 0; ; {
				end := min(offset+size, len(want))
				visible := want[offset:end]
				expectedReads := 1
				if len(visible) > 0 {
					expectedReads++
				}
				reads, counts, children = 0, 0, 0
				rows, more, err := page.PageAfter(ctx, last)
				if err != nil || !reflect.DeepEqual(rows, visible) || more != (end < len(want)) {
					t.Fatalf("cursor offset=%d size=%d got=%v more=%v want=%v err=%v", offset, size, rows, more, visible, err)
				}
				if reads != expectedReads || counts != 0 || children != len(visible) {
					t.Fatalf("cursor reads=%d counts=%d child keys=%d visible=%d", reads, counts, children, len(visible))
				}
				reads, counts, children = 0, 0, 0
				window, total, err := page.Offset(offset).AllWithCount(ctx)
				if err != nil || !reflect.DeepEqual(window, visible) || total != int64(len(want)) {
					t.Fatalf("offset=%d size=%d got=%v total=%d want=%v err=%v", offset, size, window, total, visible, err)
				}
				if counts != 1 || reads != expectedReads+1 || children != len(visible) {
					t.Fatalf("offset reads=%d counts=%d child keys=%d visible=%d", reads, counts, children, len(visible))
				}
				if len(rows) == 0 {
					break
				}
				last = &rows[len(rows)-1]
				offset = end
			}
		}
	}
	// Compare the manual extra-row pattern with trimming before eager loading.
	reads, counts, children = 0, 0, 0
	manual, err := root.WithChecks().Limit(3).All(ctx)
	if err != nil || len(manual) != 3 || children != 3 {
		t.Fatal("manual page", manual, children, err)
	}
	reads, counts, children = 0, 0, 0
	visible, more, err := root.WithChecks().Limit(2).PageAfter(ctx, nil)
	if err != nil || !more || !reflect.DeepEqual(visible, manual[:2]) || cap(visible) != 2 || children != 2 {
		t.Fatal("visible page", visible, children, err)
	}
	checkPageFailures(t, db, root, func() int { return reads })
}

// checkPageFailures rejects invalid windows before reading and keeps partial results private.
func checkPageFailures(t *testing.T, db *gorm.DB, root uptime.MonitorQuery, readCount func() int) {
	t.Helper()
	ctx := t.Context()
	before := readCount()
	if _, _, err := (uptime.Monitor{}).Query(db.Offset(1)).AllWithCount(ctx); err == nil || readCount() != before {
		t.Fatal("inherited pagination", err, readCount())
	}
	for _, bad := range []uptime.MonitorQuery{
		root, root.Limit(0), root.Limit(-1), root.Limit(math.MaxInt), root.Limit(1).Offset(1),
		root.Limit(1).With(nil), uptime.Monitor{}.Query(db.Order("id")).Limit(1),
	} {
		if rows, more, err := bad.PageAfter(ctx, nil); err == nil || rows != nil || more || readCount() != before {
			t.Fatal("invalid cursor", rows, more, err, readCount())
		}
	}
	if _, _, err := root.OrderBy("missing").Limit(1).PageAfter(ctx, &uptime.Monitor{}); err == nil || readCount() != before {
		t.Fatal("invalid sort", err, readCount())
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if rows, total, err := root.AllWithCount(canceled); !errors.Is(err, context.Canceled) || rows != nil || total != 0 {
		t.Fatal(rows, total, err)
	}
	if rows, more, err := root.Limit(1).PageAfter(canceled, nil); !errors.Is(err, context.Canceled) || rows != nil || more {
		t.Fatal(rows, more, err)
	}
	if rows, total, err := root.OrderBy("missing").AllWithCount(ctx); err == nil || rows != nil || total != 0 {
		t.Fatal("partial page", rows, total, err)
	}
	if err := db.Exec("DROP TABLE checks").Error; err != nil {
		t.Fatal(err)
	}
	if rows, more, err := root.WithChecks().Limit(1).PageAfter(ctx, nil); err == nil || rows != nil || more {
		t.Fatal("partial preload", rows, more, err)
	}
}

// checkDeferredPages protects keyset reads from scopes applied after query construction.
func checkDeferredPages(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	m := uptime.Monitor{}
	last := uptime.Monitor{ID: 2}
	for name, scope := range map[string]func(*gorm.DB) *gorm.DB{
		"offset": func(tx *gorm.DB) *gorm.DB { return tx.Offset(1) },
		"limit":  func(tx *gorm.DB) *gorm.DB { return tx.Scopes(func(inner *gorm.DB) *gorm.DB { return inner.Limit(1) }) },
		"order": func(tx *gorm.DB) *gorm.DB {
			return tx.Order(clause.OrderBy{Columns: []clause.OrderByColumn{{Column: clause.Column{Name: "id"}, Desc: true, Reorder: true}}})
		},
	} {
		q := m.Query(db.Scopes(scope)).Limit(2)
		for _, cursor := range []*uptime.Monitor{nil, &last} {
			if rows, more, err := q.PageAfter(ctx, cursor); err == nil || rows != nil || more {
				t.Fatalf("%s cursor returned %v %v %v", name, rows, more, err)
			}
		}
		if rows, err := q.AllAfter(ctx, last); err == nil || rows != nil {
			t.Fatalf("%s AllAfter returned %v %v", name, rows, err)
		}
		failed := false
		for rows, err := range q.Batches(ctx, 2) {
			if rows != nil || err == nil || failed {
				t.Fatalf("%s batches returned %v %v", name, rows, err)
			}
			failed = true
		}
		if !failed {
			t.Fatalf("%s missing batch error", name)
		}
		if name != "order" {
			if rows, n, err := q.AllWithCount(ctx); err == nil || rows != nil || n != 0 {
				t.Fatalf("%s counted %v %d %v", name, rows, n, err)
			}
		}
	}
	calls := 0
	changed := m.Query(db.Scopes(func(tx *gorm.DB) *gorm.DB {
		calls++
		if calls == 2 {
			return tx.Offset(1)
		}
		return tx
	})).Limit(2)
	if rows, n, err := changed.AllWithCount(ctx); err == nil || rows != nil || n != 0 || calls != 2 {
		t.Fatalf("changed page %v %d %d %v", rows, n, calls, err)
	}
	calls = 0
	q := m.Query(db.Scopes(func(tx *gorm.DB) *gorm.DB { calls++; return tx.Where("owner_id = ?", 1) })).Limit(2)
	rows, n, err := q.AllWithCount(ctx)
	if err != nil || n != 4 || len(rows) != 2 || rows[0].ID != 2 || rows[1].ID != 3 || calls != 2 {
		t.Fatalf("filtered page %v %d %d %v", rows, n, calls, err)
	}
	rows, more, err := q.PageAfter(ctx, &rows[1])
	if err != nil || more || len(rows) != 2 || rows[0].ID != 6 || rows[1].ID != 7 || calls != 3 {
		t.Fatalf("filtered cursor %v %v %d %v", rows, more, calls, err)
	}
}
