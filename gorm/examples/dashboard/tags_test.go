package dashboard_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/goforj/orm/gorm/examples/dashboard"
	"gorm.io/gorm"
)

// checkTagQueries protects root pagination when several join rows qualify the same monitor.
func checkTagQueries(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	for _, stmt := range []string{
		"INSERT INTO monitors (id,name) VALUES (1,'API'),(2,'DNS'),(3,'Web')",
		"INSERT INTO tags VALUES (1,'production'),(2,'critical')",
		"INSERT INTO monitor_tags VALUES (1,1),(1,2),(2,1)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	filter := dashboard.TaggedMonitors(db, "production", "critical").OrderBy("id")
	count, err := filter.Count(ctx)
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	for i := 0; i < 2; i++ {
		page, err := filter.Offset(i).Limit(1).All(ctx)
		if err != nil || len(page) != 1 || page[0].ID != int64(i+1) {
			t.Fatal(i, page, err)
		}
	}
	for _, names := range [][]string{nil, {"owner's tag"}} {
		found, err := dashboard.TaggedMonitors(db, names...).Exists(ctx)
		if err != nil || found {
			t.Fatal(names, found, err)
		}
	}
	for _, tc := range []struct {
		minimum int
		want    []dashboard.TagCount
	}{
		{0, []dashboard.TagCount{{MonitorID: 1, Tags: 2}, {MonitorID: 2, Tags: 1}, {MonitorID: 3, Tags: 0}}},
		{2, []dashboard.TagCount{{MonitorID: 1, Tags: 2}}},
	} {
		got, err := dashboard.TagCounts(ctx, db, tc.minimum)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatal(tc.minimum, got, err)
		}
	}
	marker := errors.New("rollback")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("INSERT INTO monitor_tags VALUES (?, ?)", 3, 2).Error; err != nil {
			return err
		}
		n, err := dashboard.TaggedMonitors(tx, "critical").Count(ctx)
		if err != nil {
			return err
		}
		if n != 2 {
			t.Fatalf("transaction saw %d monitors", n)
		}
		counts, err := dashboard.TagCounts(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(counts) != 3 || counts[2] != (dashboard.TagCount{MonitorID: 3, Tags: 1}) {
			t.Fatalf("audit omitted uncommitted membership: %+v", counts)
		}
		return marker
	})
	if !errors.Is(err, marker) {
		t.Fatal(err)
	}
	n, err := dashboard.TaggedMonitors(db, "critical").Count(ctx)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	counts, err := dashboard.TagCounts(ctx, db, 1)
	if err != nil || len(counts) != 2 || counts[1].MonitorID != 2 {
		t.Fatal("audit after rollback", counts, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := dashboard.TagCounts(canceled, db, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
