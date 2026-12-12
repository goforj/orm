package integration_test

import (
	"testing"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/dashboard"
	"github.com/goforj/orm/native/integration/catalog"
)

// TestRelationshipFilters distinguishes child counts from matching grandchild counts.
func TestRelationshipFilters(t *testing.T) {
	for _, dialect := range []native.Dialect{native.SQLite, native.Postgres, native.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := tagTables(t, dialect)
			for _, stmt := range []string{
				"INSERT INTO monitors(id,name,enabled,last_status) VALUES (1,'edge',true,'up'),(2,'other',true,'up'),(3,'empty',true,'up')",
				"INSERT INTO checks VALUES (1,1,'down'),(2,1,'down'),(3,2,'down'),(4,2,'up'),(5,NULL,'down')",
				"CREATE TEMPORARY TABLE notes(id BIGINT PRIMARY KEY,owner_id BIGINT,owner_kind VARCHAR(32),body VARCHAR(32))",
				"INSERT INTO notes VALUES (1,1,'check','a'),(2,2,'check','a'),(3,3,'check','a'),(4,3,'check','a'),(5,2,'monitor','a'),(6,1,NULL,'a'),(7,NULL,'monitor','a')",
				"INSERT INTO accounts VALUES (1,1,'one',1,NULL),(2,1,'two',1,NULL),(3,2,'other',1,NULL)",
				"INSERT INTO tags VALUES ('a',1,'red'),('b',1,'blue'),('c',2,'hidden')",
				"INSERT INTO memberships VALUES (1,'a'),(1,'b'),(2,'a'),(2,'c')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			db := native.Open(pool, native.Config{Dialect: dialect})
			m := dashboard.Monitor{}
			q := m.Query(db)
			path := m.WithChecks(dashboard.Check{}.WithNotes().Where("body = ?", "a")).Where("status = ?", "down")
			rows, n, err := q.Where("enabled = ?", true).WhereHasAtLeast(path, 2).Where("id > ?", 0).OrderBy("id").Limit(1).With(path).AllWithCount(ctx)
			if err != nil || n != 1 || len(rows) != 1 || rows[0].ID != 1 || len(rows[0].Checks) != 2 || len(rows[0].Checks[0].Notes) != 1 {
				t.Fatal(rows, n, err)
			}
			if row, err := q.WhereMissing(m.WithChecks()).First(ctx); err != nil || row.ID != 3 {
				t.Fatal(row, err)
			}
			if n, err := q.WhereMissing(path).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			note := dashboard.Note{}
			if n, err := note.Query(db).Where("id > ?", 1).WhereMissing(note.WithMonitor()).Count(ctx); err != nil || n != 5 {
				t.Fatal(n, err)
			}
			a := catalog.Account{}
			accounts := a.Query(native.Open(pool, native.Config{Dialect: dialect, Policy: tenantPolicy}).Shard("1"))
			if row, err := accounts.WhereHasAtLeast(a.WithTags(), 2).First(ctx); err != nil || row.ID != 1 {
				t.Fatal(row, err)
			}
			if n, err := accounts.WhereHasAtLeast(a.WithTags(), 2).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if n, err := accounts.WhereMissing(a.WithTags().Where("label = ?", "blue")).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereMissing(m.WithChecks()).Update(ctx, dashboard.Status{LastStatus: "idle"}); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestInvalidRelationshipFilters ensures malformed paths cannot authorize a write.
func TestInvalidRelationshipFilters(t *testing.T) {
	ctx := t.Context()
	m := dashboard.Monitor{}
	q := m.Query(native.Open(poolFor(t, native.SQLite), native.Config{Dialect: native.SQLite}))
	var empty *native.Path[dashboard.Monitor, dashboard.Check]
	for i, bad := range []dashboard.MonitorQuery{
		q.WhereHas(nil), q.WhereMissing(empty), q.WhereHasAtLeast(m.WithChecks(), 0),
		q.WhereHas(m.WithChecks(nil)), q.WhereMissing(m.WithChecks().Limit(1)),
		q.WhereHas(m.WithChecks(dashboard.Check{}.WithNotes().OrderByDesc("id"))),
		q.WhereMissing(m.WithChecks().OnOwner("id", "unknown", "monitor")),
		q.WhereMissing(m.WithChecks().Where("unknown = ?", 1).OnOwner("id", "name", "x")),
	} {
		if _, err := bad.WhereID(1).Delete(ctx); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := q.With(empty).All(ctx); err == nil {
		t.Fatal("nil loader")
	}
}
