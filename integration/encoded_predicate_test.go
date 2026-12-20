package integration_test

import (
	"context"
	"database/sql"
	"testing"

	"goforj.dev/orm"
)

// predicateRecord keeps a plain marker independent of the encoded key.
type predicateRecord struct {
	ID     recordCode
	Marker string
}

// predicateQuery mirrors a generated query with a named primary key.
type predicateQuery struct {
	orm.Bound[predicateRecord, recordCode, predicateQuery]
}

// TestEncodedPredicates uses a decoded key equal to another row's physical key.
// Check the survivor through database/sql so an incorrect read cannot hide a wrong deletion.
func TestEncodedPredicates(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("CREATE TEMPORARY TABLE predicate_records(id VARCHAR(64) PRIMARY KEY, marker VARCHAR(16) NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		m := orm.Model[predicateRecord]{
			Name:    "predicate_records",
			Columns: []string{"id", "marker"},
			Bind:    func(r *predicateRecord, d []any) { d[0], d[1] = &r.ID, &r.Marker },
		}
		bind := m.PrepareQuery[recordCode, predicateQuery](nil)
		q := bind(orm.Open(pool, orm.Config{Dialect: dialect}))
		id := orm.BindColumn[predicateRecord, recordCode](&m, 0)
		const first, second = "stored-a", "stored-stored-a"
		key := recordCode(first)
		wrapped := sql.Null[recordCode]{V: key, Valid: true}
		scoped := func(value any) predicateQuery {
			return bind(orm.Open(pool, orm.Config{
				Dialect: dialect,
				Policy: func(context.Context, orm.Route) ([]orm.Constraint, error) {
					return []orm.Constraint{{Column: "id", Value: value}}, nil
				},
			})).Where("id IS NOT NULL")
		}
		for _, tc := range []struct {
			name     string
			query    predicateQuery
			survivor string
		}{
			{"typed", q.Filter(id.Eq(key)), first},
			{"key", q.WhereID(key), first},
			{"keys", q.WhereIDs([]recordCode{key}), first},
			{"equality", q.Where("id = ?", key), first},
			{"nullable", q.Where("id = ?", wrapped), first},
			{"nullable pointer", q.Where("id = ?", &wrapped), first},
			{"pointer", q.Where("id = ?", &key), first},
			{"physical", q.Where("id = ?", second), first},
			{"between", q.Where("id BETWEEN ? AND ?", key, key), first},
			{"or", q.Where("id = ? OR id = ?", key, "absent"), first},
			{"variadic", q.Where("id IN ?", key, "absent"), first},
			{"slice", q.Where("id IN ?", []recordCode{key}), first},
			{"array", q.WhereIn("id", [1]recordCode{key}), first},
			{"exclude", q.WhereNotIn("id", []recordCode{key}), second},
			{"policy", scoped(key), first},
			{"policy nullable", scoped(wrapped), first},
			{"policy pointer", scoped(&key), first},
			{"policy physical", scoped(second), first},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := pool.Exec("DELETE FROM predicate_records"); err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec("INSERT INTO predicate_records VALUES ('stored-a','first'),('stored-stored-a','second')"); err != nil {
					t.Fatal(err)
				}
				want := key
				if tc.survivor == second {
					want = "a"
				}
				rows, err := tc.query.All(ctx)
				if err != nil || len(rows) != 1 || rows[0].ID != want {
					t.Errorf("read %v, %v, want key %q", rows, err, want)
				}
				if n, err := tc.query.UpdateColumn(ctx, "marker", "updated"); err != nil || n != 1 {
					t.Fatalf("update returned %d, %v", n, err)
				}
				var updated string
				if err := pool.QueryRow("SELECT id FROM predicate_records WHERE marker='updated'").Scan(&updated); err != nil || updated == tc.survivor {
					t.Fatalf("updated %q, %v, expected %q untouched", updated, err, tc.survivor)
				}
				if n, err := tc.query.Delete(ctx); err != nil || n != 1 {
					t.Fatalf("delete returned %d, %v", n, err)
				}
				var got string
				if err := pool.QueryRow("SELECT id FROM predicate_records").Scan(&got); err != nil || got != tc.survivor {
					t.Fatalf("survivor = %q, %v, want %q", got, err, tc.survivor)
				}
			})
		}
	})
}
