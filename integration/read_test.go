package integration_test

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestPages compares scoped joins, subqueries and per-parent row numbers on each driver.
func TestPages(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			root := dashboard.Monitor{}
			q := root.Query(db)
			parents := []dashboard.Monitor{{Name: "a"}, {Name: "b"}, {Name: "c"}}
			if err := q.InsertMany(ctx, parents); err != nil {
				t.Fatal(err)
			}
			c := dashboard.Check{}.Query(db)
			for _, id := range []int64{1, 2} {
				checks := []dashboard.Check{{MonitorID: id, Status: "down"}, {MonitorID: id, Status: "down"}, {MonitorID: id, Status: "up"}}
				if err := c.InsertManyWithoutIDs(ctx, checks); err != nil {
					t.Fatal(err)
				}
			}
			down := root.WithChecks().Where("status = ?", "down")
			page := q.Where("id > ?", 0).WhereHas(down).OrderBy("id").Limit(2)
			matches, n, err := page.With(down.OrderByDesc("id").Limit(1)).AllWithCount(ctx)
			if err != nil || n != 2 || len(matches) != 2 {
				t.Fatal(n, matches, err)
			}
			for i, row := range matches {
				if len(row.Checks) != 1 || row.Checks[0].ID != int64(2+i*3) {
					t.Fatal(row)
				}
			}
			for _, stmt := range []string{
				"CREATE TEMPORARY TABLE notes(id BIGINT PRIMARY KEY,owner_id BIGINT,owner_kind VARCHAR(32),body VARCHAR(32))",
				"INSERT INTO notes VALUES (1,2,'check','old'),(2,2,'check','new'),(3,5,'check','old'),(4,5,'check','new'),(5,5,'monitor','unrelated')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			notes := dashboard.Check{}.WithNotes().OrderByDesc("id").Limit(1)
			cursor := page.Limit(1).With(down.With(notes).OrderByDesc("id").Limit(1))
			first, more, err := cursor.PageAfter(ctx, nil)
			if err != nil || !more || len(first) != 1 || first[0].ID != 1 || len(first[0].Checks) != 1 || first[0].Checks[0].ID != 2 {
				t.Fatal("first parent page", first, more, err)
			}
			second, more, err := cursor.PageAfter(ctx, &first[0])
			if err != nil || more || len(second) != 1 || second[0].ID != 2 || len(second[0].Checks) != 1 || second[0].Checks[0].ID != 5 {
				t.Fatal("second parent page", second, more, err)
			}
			for index, parent := range []dashboard.Monitor{first[0], second[0]} {
				saved := parent.Checks[0].Notes
				if len(saved) != 1 || saved[0].ID != int64(2+index*2) || saved[0].OwnerID != parent.Checks[0].ID {
					t.Fatal("nested child limit", parent)
				}
			}
			latest, err := page.With(root.WithChecks().OrderByDesc("id").Limit(1)).All(ctx)
			if err != nil || len(latest) != 2 || latest[0].Checks[0].Status != "up" {
				t.Fatal(latest, err)
			}
			ids := []int64{1, 2}
			base := q.WhereIn("id", ids)
			ids[0] = 3
			found, err := orm.Pluck[int64](ctx, base.OrderBy("id"), "id")
			if err != nil || !reflect.DeepEqual(found, []int64{1, 2}) {
				t.Fatal(found, err)
			}
			if n, err := q.WhereIDs(nil).Delete(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
			if _, err := q.WhereNotIn("id", []int64{}).Delete(ctx); err == nil {
				t.Fatal("empty exclusion enabled delete")
			}
			sub := orm.WhereSubquery(base, "id", c.Where("status = ?", "up"), "monitor_id")
			if n, err := sub.Count(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			pairs, err := orm.Join(ctx, base, "id", c.Where("status = ?", "down"), "monitor_id")
			if err != nil || len(pairs) != 4 {
				t.Fatal(err, len(pairs))
			}
			for _, pair := range pairs {
				if pair.Left.ID != pair.Right.MonitorID {
					t.Fatal(pair)
				}
			}
			type owner struct{ Name string }
			type state struct{ Status string }
			slim, err := orm.JoinAs[owner, state](ctx, base, "id", c.Where("status = ?", "down"), "monitor_id")
			if err != nil || len(slim) != 4 {
				t.Fatal(err, len(slim))
			}
			for _, pair := range slim {
				if pair.Left.Name == "" || pair.Right.Status != "down" {
					t.Fatal(pair)
				}
			}
			type unknown struct{ Missing int64 }
			if _, err := orm.JoinAs[unknown, state](ctx, base, "id", c, "monitor_id"); err == nil {
				t.Fatal("unknown owner field")
			}
			if _, err := orm.JoinAs[owner, unknown](ctx, base, "id", c, "monitor_id"); err == nil {
				t.Fatal("unknown child field")
			}
			if _, err := orm.JoinAs[owner, state](ctx, base.Limit(1), "id", c, "monitor_id"); err == nil {
				t.Fatal("lost window")
			}
			result, err := orm.Aggregate[int64](ctx, base, "max", "id")
			if err != nil || result == nil || *result != 2 {
				t.Fatal(result, err)
			}
			if empty, err := orm.Aggregate[int64](ctx, q.WhereID(99), "min", "id"); err != nil || empty != nil {
				t.Fatal(empty, err)
			}
			var pages []int
			if err := q.Batches(ctx, 2, func(ms []dashboard.Monitor) error { pages = append(pages, len(ms)); return nil }); err != nil || !reflect.DeepEqual(pages, []int{2, 1}) {
				t.Fatal(pages, err)
			}
			halt := errors.New("enough")
			if err := q.Each(ctx, func(dashboard.Monitor) error { return halt }); !errors.Is(err, halt) {
				t.Fatal(err)
			}
			if pool.Stats().InUse != 0 {
				t.Fatal("cursor did not close")
			}
			plan, args, err := q.Where("name = ? OR id = ?", "sensitive", 3).WhereHas(down).Offset(1).Inspect(ctx)
			if err != nil || strings.Contains(plan, "sensitive") || args != 3 || !strings.Contains(plan, " OR ") {
				t.Fatal(plan, args, err)
			}
			if err := db.Raw(ctx, "SELECT 1", func(rows *sql.Rows) error {
				if !rows.Next() {
					return errors.New("no result")
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestGuardedExpressions checks policy injection at each derived source, not only the root.
func TestGuardedExpressions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool, db := catalogFor(t, dialect)
		for _, stmt := range []string{
			"INSERT INTO accounts(id,tenant_id,name,version) VALUES (1,1,'ok',0),(2,2,'secret',0)",
			"INSERT INTO tags VALUES ('ok',1,'ok'),('hidden',2,'bad')",
			"INSERT INTO memberships VALUES (1,'ok'),(1,'hidden'),(2,'ok')",
			"INSERT INTO profiles(account_id,tenant_id) VALUES (1,2),(2,1)",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		a := catalog.Account{}
		q := a.Query(db)
		if rows, err := q.Where("id = ? OR id = ?", 2, 1).All(ctx); err != nil || len(rows) != 1 || rows[0].ID != 1 {
			t.Fatal(rows, err)
		}
		if n, err := q.Where("id = ? OR id = ?", 2, 1).Update(ctx, catalog.AccountNameUpdate{Name: "safe"}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if n, err := q.WhereHas(a.WithTags().Where("label = ?", "bad")).Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if n, err := q.WhereHas(a.WithTags()).Count(ctx); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		profiles := catalog.Profile{}.Query(db)
		type accountName struct{ Name string }
		type profileTenant struct{ TenantID int64 }
		if pairs, err := orm.JoinAs[accountName, profileTenant](ctx, q, "id", profiles, "account_id"); err != nil || len(pairs) != 0 {
			t.Fatal(pairs, err)
		}
		if pairs, err := orm.Join(ctx, q, "id", profiles, "account_id"); err != nil || len(pairs) != 0 {
			t.Fatal(pairs, err)
		}
		if n, err := profiles.WhereHas(catalog.Profile{}.WithAccount()).Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		if err := db.Raw(ctx, "SELECT 1", nil); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		if _, err := orm.Join(ctx, q, "id", catalog.Profile{}.Query(db.Shard("2")), "account_id"); err == nil {
			t.Fatal("cross-shard join")
		}
		if err := q.WithTags().Load(ctx, []catalog.Account{{ID: 2}}); !errors.Is(err, orm.ErrScope) {
			t.Fatal("unauthorized page", err)
		}
		page := []catalog.Account{{ID: 1}, {ID: 1}}
		if err := q.WithTags().Load(ctx, page); err != nil || len(page[0].Tags) != 1 || len(page[1].Tags) != 1 {
			t.Fatal(page, err)
		}
		if err := q.WhereID(1).WithTags().Load(ctx, nil); err == nil {
			t.Fatal("discarded filter")
		}
	})
}

// TestChildOrder verifies grouped and interleaved child scans own disjoint attachment ranges.
func TestChildOrder(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.MySQL, orm.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			m := dashboard.Monitor{}
			q := m.Query(db)
			parents := []dashboard.Monitor{{Name: "a"}, {Name: "b"}, {Name: "c"}}
			if err := q.InsertMany(ctx, parents); err != nil {
				t.Fatal(err)
			}
			children := []dashboard.Check{
				{MonitorID: parents[0].ID, Status: "a1"}, {MonitorID: parents[1].ID, Status: "b1"},
				{MonitorID: parents[0].ID, Status: "a2"}, {MonitorID: parents[1].ID, Status: "b2"},
			}
			if err := children[0].Query(db).InsertManyWithoutIDs(ctx, children); err != nil {
				t.Fatal(err)
			}
			for _, path := range []orm.Load[dashboard.Monitor]{m.WithChecks().OrderBy("monitor_id").OrderByDesc("id"), m.WithChecks().OrderByDesc("id")} {
				got, err := q.OrderBy("id").With(path).All(ctx)
				if err != nil || len(got) != 3 || got[2].Checks != nil {
					t.Fatal(got, err)
				}
				for _, row := range got[:2] {
					if len(row.Checks) != 2 || cap(row.Checks) != 2 || row.Checks[0].Status != row.Name+"2" || row.Checks[1].Status != row.Name+"1" {
						t.Fatal(row)
					}
				}
				got[0].Checks = append(got[0].Checks, dashboard.Check{})
				if got[1].Checks[0].Status != "b2" {
					t.Fatal("sibling overwritten")
				}
			}
		})
	}
}

// TestEachBindingOwnership checks that a custom binding can refer to its own scanned fields.
func TestEachBindingOwnership(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		type record struct {
			ID  int64
			Ref *int64
		}
		pool := poolFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO monitors (name,enabled) VALUES ('a',true),('b',true)"); err != nil {
			t.Fatal(err)
		}
		m := orm.Model[record]{Name: "monitors", Columns: []string{"id"}, Bind: func(row *record, dest []any) { row.Ref = &row.ID; dest[0] = &row.ID }}
		var saved []record
		err := m.Query(orm.Open(pool, orm.Config{Dialect: dialect})).OrderBy("id").Each(t.Context(), func(row record) error { saved = append(saved, row); return nil })
		if err != nil || len(saved) != 2 || *saved[0].Ref != saved[0].ID || *saved[1].Ref != saved[1].ID {
			t.Fatalf("retained rows changed: %+v, %v", saved, err)
		}
	})
}
