package dashboard_test

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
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
