package integration_test

import (
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
)

// TestColumnAggregates distinguishes null groups, empty queries and a real zero on every driver.
func TestColumnAggregates(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.ExecContext(ctx, "INSERT INTO monitors VALUES (1,' X ',true,'up',0),(2,'X',true,'up',3),(3,'Y',true,'down',3),(4,'Z',true,'down',NULL),(5,'hidden',false,'down',90)"); err != nil {
				t.Fatal(err)
			}
			m := dashboard.Monitor{}.Columns()
			q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect})).Filter(m.Enabled.Eq(true))
			owners := m.OwnerID.From(q)
			if n, err := q.Count(ctx); err != nil || n != 4 {
				t.Fatal(n, err)
			}
			if n, err := owners.Count(ctx); err != nil || n != 3 {
				t.Fatal(n, err)
			}
			if n, err := owners.CountDistinct(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := m.Name.Trim().From(q).CountDistinct(ctx); err != nil || n != 3 {
				t.Fatal(n, err)
			}
			if sum, err := owners.Sum(ctx); err != nil || sum == nil || *sum != 6 {
				t.Fatal(sum, err)
			}
			if mean, err := m.ID.From(q).Avg(ctx); err != nil || mean == nil || *mean != 2.5 {
				t.Fatal(mean, err)
			}
			if sum, err := m.OwnerID.From(q.WhereID(1)).Sum(ctx); err != nil || sum == nil || *sum != 0 {
				t.Fatal(sum, err)
			}
			for _, id := range []int64{4, 99} {
				empty := m.OwnerID.From(q.WhereID(id))
				if n, err := empty.Count(ctx); err != nil || n != 0 {
					t.Fatal(n, err)
				}
				if n, err := empty.CountDistinct(ctx); err != nil || n != 0 {
					t.Fatal(n, err)
				}
				if sum, err := empty.Sum(ctx); err != nil || sum != nil {
					t.Fatal(sum, err)
				}
				if mean, err := empty.Avg(ctx); err != nil || mean != nil {
					t.Fatal(mean, err)
				}
			}
			for _, bad := range []dashboard.MonitorQuery{q.Limit(1), q.Sort(m.ID.Desc()), q.WithChecks(), q.Where("missing = ?", 1)} {
				v := m.OwnerID.From(bad)
				if _, err := v.Count(ctx); err == nil {
					t.Fatal("ignored count scope")
				}
				if _, err := v.CountDistinct(ctx); err == nil {
					t.Fatal("ignored distinct count scope")
				}
				if _, err := v.Sum(ctx); err == nil {
					t.Fatal("ignored sum scope")
				}
				if _, err := v.Avg(ctx); err == nil {
					t.Fatal("ignored average scope")
				}
			}
		})
	}
}
