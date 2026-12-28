package integration_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"goforj.dev/orm"
)

// TestPivotOwnerMultiplicity preserves zero keys, duplicate pairs and callback order during attachment.
func TestPivotOwnerMultiplicity(t *testing.T) {
	pool := poolFor(t, orm.SQLite)
	for _, stmt := range []string{
		"CREATE TEMPORARY TABLE pivot_owners(id BIGINT PRIMARY KEY)",
		"CREATE TEMPORARY TABLE pivot_targets(id BIGINT PRIMARY KEY)",
		"CREATE TEMPORARY TABLE pivot_links(owner_id BIGINT,target_id BIGINT)",
		"INSERT INTO pivot_owners VALUES(0),(1),(2)",
		"INSERT INTO pivot_targets VALUES(0),(1),(2)",
		"INSERT INTO pivot_links VALUES(0,0),(1,0),(0,0),(0,1),(1,2)",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	type parent struct {
		ID      int
		Targets []int
	}
	type link struct{ owner, target int }
	m := orm.Model[parent]{Name: "pivot_owners", Columns: []string{"id"}, Bind: func(r *parent, d []any) { d[0] = &r.ID }}
	j := orm.Model[link]{Name: "pivot_links", Columns: []string{"owner_id", "target_id"}, Bind: func(r *link, d []any) { d[0], d[1] = &r.owner, &r.target }}
	c := orm.Model[int]{Name: "pivot_targets", Columns: []string{"id"}, Bind: func(r *int, d []any) { d[0] = r }}
	for _, limit := range []int{-1, 1, 2, 0} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			var events []string
			cfg := orm.Config{Dialect: orm.SQLite}
			cfg.Hooks.Before = func(_ context.Context, _ orm.DB, e orm.Event) error {
				events = append(events, "before "+e.Table)
				return nil
			}
			cfg.Hooks.After = func(_ context.Context, _ orm.DB, e orm.Event) error {
				events = append(events, "after "+e.Table)
				return nil
			}
			path := orm.Through(&j, &c, "owner_id", "target_id", "id",
				func(r *parent) int { return r.ID },
				func(r *link) int { return r.owner },
				func(r *link) int { return r.target },
				func(r *int) int { return *r },
				func(r *parent, rows []int) {
					events = append(events, fmt.Sprint("set ", r.ID))
					r.Targets = rows
				},
			).OrderBy("id")
			if limit >= 0 {
				path = path.Limit(limit)
			}
			rows, err := m.Query(orm.Open(pool, cfg)).OrderBy("id").With(path).All(t.Context())
			expected := []parent{{ID: 0, Targets: []int{0, 0, 1}}, {ID: 1, Targets: []int{0, 2}}, {ID: 2}}
			if limit >= 0 {
				for i := range expected {
					if len(expected[i].Targets) > limit {
						expected[i].Targets = expected[i].Targets[:limit]
					}
					if len(expected[i].Targets) == 0 {
						expected[i].Targets = nil
					}
				}
			}
			if err != nil || !reflect.DeepEqual(rows, expected) {
				t.Fatal(rows, expected, err)
			}
			want := []string{"before pivot_owners", "before pivot_links", "after pivot_links"}
			if limit != 0 {
				want = append(want, "before pivot_targets", "after pivot_targets")
			}
			want = append(want, "set 0", "set 1", "set 2", "after pivot_owners")
			if !reflect.DeepEqual(events, want) {
				t.Fatal(events, want)
			}
		})
	}
}
