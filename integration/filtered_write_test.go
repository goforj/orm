package integration_test

import (
	"context"
	"errors"
	"testing"

	"goforj.dev/orm"
)

// TestFilteredWriteReuse forces a change in tenant, range and assignment on a warm template.
func TestFilteredWriteReuse(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	if _, err := pool.Exec("CREATE TEMPORARY TABLE filtered_jobs (id INTEGER PRIMARY KEY, tenant INTEGER, status TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("INSERT INTO filtered_jobs VALUES (1,7,'old'),(2,7,'old'),(3,8,'old'),(4,7,'old'),(5,8,'old'),(6,8,'old')"); err != nil {
		t.Fatal(err)
	}
	type tenantKey struct{}
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite,
		Policy: func(ctx context.Context, _ orm.Route) ([]orm.Constraint, error) {
			return []orm.Constraint{{Column: "tenant", Value: ctx.Value(tenantKey{})}}, nil
		},
	})
	model := orm.Model[directCheck]{Name: "filtered_jobs", Columns: []string{"id", "tenant", "status"}}
	id := orm.BindNumberColumn[directCheck, int64](&model, 0)
	status := orm.BindColumn[directCheck, string](&model, 2)
	base := model.Query(db)
	cases := []struct {
		tenant, low, high, count int64
		label                    string
	}{
		{7, 2, 4, 2, "a"},
		{8, 3, 5, 2, "b"},
		{7, 2, 2, 1, "c"},
	}
	check := func(want string) {
		t.Helper()
		var got string
		err := pool.QueryRow("SELECT GROUP_CONCAT(id || ':' || status, ',') FROM (SELECT id,status FROM filtered_jobs ORDER BY id)").Scan(&got)
		if err != nil || got != want {
			t.Fatalf("rows = %q, want %q: %v", got, want, err)
		}
	}
	for _, tc := range cases {
		ctx := context.WithValue(t.Context(), tenantKey{}, tc.tenant)
		q := base.Filter(id.Gte(tc.low), id.Lte(tc.high))
		if n, err := q.Update(ctx, status.Set(tc.label)); err != nil || n != tc.count {
			t.Fatal(tc, n, err)
		}
	}
	const want = "1:old,2:c,3:b,4:a,5:b,6:old"
	check(want)
	abort := errors.New("rollback filtered delete")
	for _, tc := range cases {
		ctx := context.WithValue(t.Context(), tenantKey{}, tc.tenant)
		err := db.Transaction(ctx, func(tx orm.DB) error {
			q := model.Query(tx).Filter(id.Gte(tc.low), id.Lte(tc.high))
			if n, err := q.Delete(ctx); err != nil || n != tc.count {
				t.Errorf("delete %v affected %d rows: %v", tc, n, err)
			}
			return abort
		})
		if !errors.Is(err, abort) {
			t.Fatal(err)
		}
		check(want)
	}
	ctx := context.WithValue(t.Context(), tenantKey{}, int64(8))
	if n, err := base.Filter(id.Gte(3), id.Lte(5)).Delete(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	check("1:old,2:c,4:a,6:old")
}
