package dashboard_test

import (
	"reflect"
	"testing"

	"github.com/goforj/orm"
	"github.com/goforj/orm/examples/dashboard/uptime"
	"gorm.io/gorm"
)

// checkFilterComposition exercises the same owner scope in a read, a subquery, and a conditional update.
func checkFilterComposition(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, stmt := range []string{
		"INSERT INTO users VALUES (1,'North'), (2,'South')",
		"INSERT INTO monitors (id,name,last_status,owner_id) VALUES (1,'API','up',1),(2,'DNS','down',1),(3,'DNS','down',2),(4,'Mail','up',NULL)",
		"INSERT INTO checks VALUES (1,2,'late'),(2,3,'late')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	root := uptime.Monitor{}.Query(db)
	owned := root.Where("owner_id = ?", 1)
	alerts := owned.Where("name = ?\nOR\nlast_status = ?", "API", "down")
	got, err := orm.Values[int64](ctx, alerts, "id")
	if err != nil || !reflect.DeepEqual(got, []int64{1, 2}) {
		t.Fatal("grouped read", got, err)
	}
	n, err := owned.Where("name = ? -- display name", "API").Count(ctx)
	if err != nil || n != 1 {
		t.Fatal("filter with a trailing comment", n, err)
	}
	late := db.Table("checks").Select("monitor_id").Where("status = ?", "late")
	got, err = orm.Values[int64](ctx, alerts.Where("id IN (?)", late), "id")
	if err != nil || !reflect.DeepEqual(got, []int64{2}) {
		t.Fatal("bound subquery", got, err)
	}
	for _, ids := range [][]int64{nil, {}, {2, 3}} {
		n, err := owned.Where("id IN ?", ids).Count(ctx)
		if err != nil || n != int64(min(1, len(ids))) {
			t.Fatal(ids, n, err)
		}
	}
	n, err = alerts.Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "acknowledged"})
	if err != nil || n != 2 {
		t.Fatal("grouped update", n, err)
	}
	status, err := orm.Value[string](ctx, root.Where("owner_id = ?", 2), "last_status")
	if err != nil || status != "down" {
		t.Fatal("other owner", status, err)
	}
	n, err = root.Where("owner_id IS NULL").Count(ctx)
	if err != nil || n != 1 {
		t.Fatal("NULL", n, err)
	}
}
