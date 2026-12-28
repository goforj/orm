package integration_test

import (
	"context"
	"errors"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestOrderedReadPlanExecution keeps warmed reads scoped and routed with current child bindings.
func TestOrderedReadPlanExecution(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	for _, shard := range []string{"east", "west"} {
		for _, statement := range []string{
			"CREATE TEMPORARY TABLE " + shard + "_monitors AS SELECT * FROM monitors",
			"CREATE TEMPORARY TABLE " + shard + "_checks AS SELECT *, 0 AS tenant_id FROM checks",
			"INSERT INTO " + shard + "_monitors VALUES(2,'second',true,'up',1),(1,'first',true,'up',1),(3,'third',true,'up',2)",
			"INSERT INTO " + shard + "_checks VALUES(1,1,'" + shard + "',1),(2,1,'" + shard + "',1),(3,2,'" + shard + "',1),(4,2,'" + shard + "',1),(5,3,'" + shard + "',2),(6,3,'" + shard + "',2),(99,1,'hidden',2)",
		} {
			if _, err := pool.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	tenant, deniedTable := int64(1), ""
	denied := errors.New("read policy denied")
	db := orm.Open(pool, orm.Config{
		Dialect: orm.SQLite,
		Table:   func(shard, table string) (string, error) { return shard + "_" + table, nil },
		Policy: func(_ context.Context, route orm.Route) ([]orm.Constraint, error) {
			if route.Table == deniedTable {
				return nil, denied
			}
			column := "tenant_id"
			if route.Table == "monitors" {
				column = "owner_id"
			}
			return []orm.Constraint{{Column: column, Value: tenant}}, nil
		},
	})
	model := orm.Model[dashboard.Monitor]{
		Name: "monitors", Columns: []string{"id", "name", "enabled", "last_status", "owner_id"},
		ID: func(row *dashboard.Monitor) *int64 { return &row.ID },
		Bind: func(row *dashboard.Monitor, dest []any) {
			dest[0], dest[1], dest[2], dest[3], dest[4] = &row.ID, &row.Name, &row.Enabled, &row.LastStatus, &row.OwnerID
		},
	}
	start := model.PrepareQuery[int64, dashboard.MonitorQuery](nil)
	checks := orm.Model[dashboard.Check]{
		Name: "checks", Columns: []string{"id", "monitor_id", "status", "tenant_id"},
		Bind: func(row *dashboard.Check, dest []any) {
			dest[0], dest[1], dest[2], dest[3] = &row.ID, &row.MonitorID, &row.Status, new(int64)
		},
	}
	path := orm.Related(&checks, "monitor_id",
		func(row *dashboard.Monitor) *int64 { return &row.ID },
		func(row *dashboard.Check) *int64 { return &row.MonitorID },
		func(row *dashboard.Monitor, children []dashboard.Check) { row.Checks = children },
	).OrderByDesc("id")
	for _, test := range []struct {
		shard  string
		tenant int64
		after  int64
		ids    []int64
	}{
		{"east", 1, 0, []int64{2, 1}},
		{"east", 1, 0, []int64{2, 1}},
		{"east", 2, 0, []int64{3}},
		{"east", 1, 1, []int64{2}},
		{"west", 1, 0, []int64{2, 1}},
		{"east", 1, 0, []int64{2, 1}},
	} {
		tenant = test.tenant
		rows, err := start(db.Shard(test.shard)).Where("id > ?", test.after).OrderByDesc("id").With(path).All(t.Context())
		if err != nil || len(rows) != len(test.ids) {
			t.Fatalf("%+v: rows=%+v error=%v", test, rows, err)
		}
		for i, row := range rows {
			if row.ID != test.ids[i] || row.OwnerID == nil || *row.OwnerID != tenant || len(row.Checks) != 2 {
				t.Fatalf("%+v: parent=%+v", test, row)
			}
			for j, child := range row.Checks {
				if child.ID != 2*row.ID-int64(j) || child.MonitorID != row.ID || child.Status != test.shard {
					t.Fatalf("%+v: child=%+v", test, child)
				}
			}
		}
	}
	for _, table := range []string{"monitors", "checks"} {
		deniedTable = table
		if _, err := start(db.Shard("east")).Where("id > ?", 0).OrderByDesc("id").With(path).All(t.Context()); !errors.Is(err, denied) {
			t.Fatalf("denied %s: %v", table, err)
		}
	}
}
