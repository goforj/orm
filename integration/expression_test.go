package integration_test

import (
	"context"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestMappedExpressions exercises normalization, column comparisons and portable null ordering under policy.
func TestMappedExpressions(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			root := dashboard.Monitor{}.Query(db)
			firstOwner, secondOwner, thirdOwner := int64(10), int64(20), int64(30)
			rows := []dashboard.Monitor{{Name: " Z ", Enabled: true, OwnerID: &firstOwner}, {Name: " a ", Enabled: true, OwnerID: &secondOwner}, {Name: "a", Enabled: false, OwnerID: &thirdOwner}}
			if err := root.InsertMany(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			db = orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(_ context.Context, route orm.Route) ([]orm.Constraint, error) {
				if route.Table != "monitors" {
					return nil, nil
				}
				return []orm.Constraint{{Column: "enabled", Value: true}}, nil
			}})
			q := dashboard.Monitor{}.Query(db)
			if _, err := pool.Exec("INSERT INTO checks(monitor_id,status) SELECT id,' UP ' FROM monitors"); err != nil {
				t.Fatal(err)
			}
			path := dashboard.Monitor{}.WithChecks().Where("LOWER(TRIM(status)) = ?", "up")
			if n, err := q.WhereHas(path).Count(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			loaded, err := q.With(path.OrderBy("TRIM(status) NULLS LAST")).All(t.Context())
			if err != nil || len(loaded) != 2 || len(loaded[0].Checks) != 1 {
				t.Fatal(loaded, err)
			}
			got, err := q.Where("LOWER(TRIM(name)) = LOWER(?)", "A").WhereColumn("id", "<", "owner_id").All(t.Context())
			if err != nil || len(got) != 1 || got[0].Name != " a " {
				t.Fatal(got, err)
			}
			// Raw fixture setup gives one row a nullable sort value without relying on zero-value inserts.
			if _, err := pool.Exec("UPDATE monitors SET owner_id = NULL WHERE name = ' Z '"); err != nil {
				t.Fatal(err)
			}
			got, err = q.OrderBy("owner_id NULLS LAST,LOWER(TRIM(name)) DESC,id").All(t.Context())
			if err != nil || len(got) != 2 || got[0].Name != " a " || got[1].Name != " Z " {
				t.Fatal(got, err)
			}
			if n, err := q.Where("LOWER(TRIM(name)) IN ?", []string{"a", "z"}).Count(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := q.Where("LOWER(TRIM(name)) = ? OR LOWER(TRIM(name)) = ?", "a", "z").Delete(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := root.Count(t.Context()); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestComputedFields checks parameter order, nullable fallbacks and ordering by the first available value.
func TestComputedFields(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,owner_id) VALUES(1,' A ',true,7),(2,' B ',true,NULL),(3,' C ',false,1)"); err != nil {
				t.Fatal(err)
			}
			q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Where("enabled = ?", true)
			type item struct {
				Label           string
				Owner, Priority int64
			}
			rows, err := orm.ProjectWith[item](ctx, q.Where("COALESCE(owner_id,id) > ?", 1).OrderBy("COALESCE(owner_id,id),id DESC"),
				q.SelectAs("LOWER(TRIM(name))", "Label"), q.SelectAs("COALESCE(owner_id,?)", "Owner", 42), q.SelectAs("COALESCE(owner_id,id)", "Priority"))
			if err != nil || len(rows) != 2 || rows[0] != (item{"b", 42, 2}) || rows[1] != (item{"a", 7, 7}) {
				t.Fatal(rows, err)
			}
			for _, expr := range []string{"COALESCE(owner_id,unknown)", "COALESCE(owner_id,0)", "COALESCE(id,name,owner_id)", "COALESCE(id,?)", "COALESCE(id,)", "COALESCE(id,owner_id))", "COALESCE(id,owner_id);DELETE"} {
				if _, err := q.OrderBy(expr).All(ctx); err == nil {
					t.Fatal(expr)
				}
				if _, err := orm.ProjectWith[struct{ Value int }](ctx, q, q.SelectAs(expr, "Value")); err == nil {
					t.Fatal(expr)
				}
			}
			if _, err := orm.ProjectWith[struct{ Value int }](ctx, q, q.SelectAs("LOWER(name)", "Value", 1)); err == nil {
				t.Fatal("extra argument")
			}
		})
	}
}
