package integration_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestBooleanFilters preserves bound argument order and tenant visibility on generated queries.
func TestBooleanFilters(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		for _, bit := range []bool{true, false} {
			t.Run(fmt.Sprint(bit), func(t *testing.T) {
				ctx := t.Context()
				pool := poolFor(t, dialect)
				if dialect == orm.SQLite {
					for _, statement := range []string{
						`ALTER TABLE monitors ADD COLUMN "TRUE" INTEGER NOT NULL DEFAULT 0`,
						`ALTER TABLE monitors ADD COLUMN "FALSE" INTEGER NOT NULL DEFAULT 1`,
					} {
						if _, err := pool.Exec(statement); err != nil {
							t.Fatal(err)
						}
					}
				}
				if _, err := pool.Exec("INSERT INTO monitors(id,name,enabled,last_status,owner_id) VALUES(1,'yes',true,'original',1),(2,'no',false,'original',1),(3,'hidden-yes',true,'original',2),(4,'hidden-no',false,'original',2)"); err != nil {
					t.Fatal(err)
				}
				db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
					return []orm.Constraint{{Column: "owner_id", Value: int64(1)}}, nil
				}})
				q := dashboard.Monitor{}.Query(db)
				m := dashboard.Monitor{}.Columns()
				condition, wantID := orm.IsTrue(m.Enabled), int64(1)
				if !bit {
					condition, wantID = orm.IsFalse(m.Enabled), 2
				}
				filtered := q.Where("name <> ?", "absent").Filter(condition).Filter(m.ID.Gt(0))
				for attempt := range 2 {
					if statement, count, err := filtered.Inspect(ctx); err != nil || count != 3 {
						t.Fatalf("helper query has %d bindings: %s: %v", count, statement, err)
					}
					rows, err := filtered.All(ctx)
					if err != nil || len(rows) != 1 || rows[0].ID != wantID || rows[0].Enabled != bit {
						t.Fatal(rows, err)
					}
					if n, err := filtered.Update(ctx, m.LastStatus.Set(fmt.Sprintf("changed-%d", attempt))); err != nil || n != 1 {
						t.Fatal(n, err)
					}
				}
				if _, count, err := q.Filter(m.Enabled.Eq(bit)).Inspect(ctx); err != nil || count != 2 {
					t.Fatal("Eq must retain its boolean binding", count, err)
				}
				if n, err := q.Filter(orm.IsTrue(m.Enabled).Or(orm.IsFalse(m.Enabled))).Count(ctx); err != nil || n != 2 {
					t.Fatal("boolean alternatives escaped the scope", n, err)
				}
				var updated int64
				if err := pool.QueryRow("SELECT id FROM monitors WHERE last_status='changed-1'").Scan(&updated); err != nil || updated != wantID {
					t.Fatal("updated the wrong row", updated, err)
				}
				if n, err := filtered.Delete(ctx); err != nil || n != 1 {
					t.Fatal(n, err)
				}
				all := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
				rows, err := all.OrderBy("id").All(ctx)
				if err != nil || len(rows) != 3 || rows[0].ID != 3-wantID || rows[1].ID != 3 || rows[2].ID != 4 {
					t.Fatal("deleted the wrong row", rows, err)
				}
			})
		}
	})
}

// booleanFilterRow distinguishes SQL NULL from a stored false value.
type booleanFilterRow struct {
	ID        int64
	TenantID  int64
	Published *bool
	Label     string
}

// booleanFilterQuery exercises negated groups through the same wrapper as generated queries.
type booleanFilterQuery struct {
	orm.Bound[booleanFilterRow, int64, booleanFilterQuery]
}

// TestNullableBooleanFilters preserves SQL NULL semantics through reads and scoped writes.
func TestNullableBooleanFilters(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		statement := "CREATE TEMPORARY TABLE boolean_rows(id BIGINT PRIMARY KEY,tenant_id BIGINT,published BOOLEAN,label VARCHAR(40)"
		if dialect == orm.SQLite {
			statement += `,"TRUE" INTEGER NOT NULL DEFAULT 0,"FALSE" INTEGER NOT NULL DEFAULT 1`
		}
		if _, err := pool.Exec(statement + ")"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO boolean_rows(id,tenant_id,published,label) VALUES(1,1,true,'yes'),(2,1,false,'no'),(3,1,NULL,'null'),(4,2,true,'hidden-yes'),(5,2,false,'hidden-no'),(6,2,NULL,'hidden-null')"); err != nil {
			t.Fatal(err)
		}
		model := orm.Model[booleanFilterRow]{
			Name: "boolean_rows", Columns: []string{"id", "tenant_id", "published", "label"},
			ID: func(row *booleanFilterRow) *int64 { return &row.ID },
			Bind: func(row *booleanFilterRow, args []any) {
				args[0], args[1], args[2], args[3] = &row.ID, &row.TenantID, &row.Published, &row.Label
			},
		}
		db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
			return []orm.Constraint{{Column: "tenant_id", Value: int64(1)}}, nil
		}})
		q := model.PrepareQuery[int64, booleanFilterQuery](nil)(db)
		published := orm.BindNullableColumn[booleanFilterRow, bool](&model, 2)
		label := orm.BindTextColumn[booleanFilterRow, string](&model, 3)
		for _, test := range []struct {
			condition orm.Condition[booleanFilterRow]
			wantID    int64
			want      bool
		}{
			{orm.IsTrue(published), 1, true},
			{orm.IsFalse(published), 2, false},
		} {
			filtered := q.Filter(test.condition).Where("label <> ?", "absent")
			if statement, count, err := filtered.Inspect(ctx); err != nil || count != 2 {
				t.Fatal(statement, count, err)
			}
			rows, err := filtered.All(ctx)
			if err != nil || len(rows) != 1 || rows[0].ID != test.wantID || rows[0].Published == nil || *rows[0].Published != test.want {
				t.Fatal(rows, err)
			}
			if n, err := q.Filter(published.Eq(test.want)).Count(ctx); err != nil || n != 1 {
				t.Fatal("nullable Eq changed", n, err)
			}
			if matches, err := q.Filter(orm.EqBoolLiteral(published, test.want)).All(ctx); err != nil || len(matches) != 1 || matches[0].ID != test.wantID {
				t.Fatal("literal selected the wrong rows", matches, err)
			}
			if n, err := filtered.Update(ctx, label.Set("changed")); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		if rows, err := q.Filter(published.IsNull()).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 3 || rows[0].Published != nil {
			t.Fatal("NULL was treated as false", rows, err)
		}
		if n, err := q.Filter(orm.IsTrue(published).Or(orm.IsFalse(published))).Count(ctx); err != nil || n != 2 {
			t.Fatal("boolean alternatives included NULL or another tenant", n, err)
		}
		if n, err := q.WhereNot(q.Filter(orm.IsTrue(published))).Count(ctx); err != nil || n != 1 {
			t.Fatal("negated true included NULL", n, err)
		}
		for _, condition := range []orm.Condition[booleanFilterRow]{orm.IsTrue(published), orm.IsFalse(published)} {
			if n, err := q.Where("label = ?", "changed").Filter(condition).Delete(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		all := model.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
		rows, err := all.OrderBy("id").All(ctx)
		want := []booleanFilterRow{
			{ID: 3, TenantID: 1, Label: "null"},
			{ID: 4, TenantID: 2, Published: new(true), Label: "hidden-yes"},
			{ID: 5, TenantID: 2, Published: new(false), Label: "hidden-no"},
			{ID: 6, TenantID: 2, Label: "hidden-null"},
		}
		if err != nil || !reflect.DeepEqual(rows, want) {
			t.Fatal("scoped writes changed the wrong rows", rows, err)
		}
	})
}
