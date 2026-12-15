package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestEmptyExclusion preserves outer filters without treating an unrestricted OR as a write guard.
func TestEmptyExclusion(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			db := orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			if err := q.InsertMany(ctx, []dashboard.Monitor{{Name: "one"}, {Name: "two"}}); err != nil {
				t.Fatal(err)
			}
			empty := []int64{}
			for _, query := range []dashboard.MonitorQuery{q.Where("id NOT IN ? OR id = ?", empty, 5), q.Where("name = ? OR id NOT IN ?", "other", empty)} {
				if n, err := query.Count(ctx); err != nil || n != 2 {
					t.Fatal(n, err)
				}
				if _, err := query.Delete(ctx); err == nil {
					t.Fatal("unrestricted delete")
				}
			}
			if n, err := q.Where("name = ?", "one").Where("id NOT IN ? OR id = ?", empty, 5).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if _, err := q.Where("id NOT IN ? OR absent = ?", empty, 5).Count(ctx); err == nil {
				t.Fatal("invalid OR branch ignored")
			}
		})
	}
}

// TestKeyPairs excludes crossed identities and preserves placeholder offsets on both sides.
func TestKeyPairs(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			q := membershipQuery(t, dialect)
			rows := []catalog.Membership{{AccountID: 1, TagID: "a"}, {AccountID: 1, TagID: "b"}, {AccountID: 2, TagID: "a"}, {AccountID: 2, TagID: "b"}}
			if err := q.InsertMany(ctx, rows); err != nil {
				t.Fatal(err)
			}
			ids := []catalog.MembershipKey{{AccountID: 1, TagID: "a"}, {AccountID: 2, TagID: "b"}}
			pair := q.Where("account_id > ?", 0).WhereIDs(ids).Where("tag_id <> ?", "c")
			ids[0] = ids[1]
			got, err := pair.OrderBy("account_id").All(ctx)
			if err != nil || len(got) != 2 || got[0] != rows[0] || got[1] != rows[3] {
				t.Fatal(got, err)
			}
			if n, err := pair.Delete(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if n, err := q.Count(ctx); err != nil || n != 2 {
				t.Fatal(n, err)
			}
		})
	}
}

// BenchmarkNativeKeyLists includes the complete SQL compiler without driver latency.
func BenchmarkNativeKeyLists(b *testing.B) {
	db := orm.Open(new(sql.DB), orm.Config{Dialect: orm.Postgres})
	ids := make([]int64, 128)
	pairs := make([]catalog.MembershipKey, len(ids))
	for i := range ids {
		ids[i] = int64(i + 1)
		pairs[i] = catalog.MembershipKey{AccountID: ids[i], TagID: "a"}
	}
	for _, kind := range []string{"scalar", "pair"} {
		b.Run(kind, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var n int
				var err error
				if kind == "scalar" {
					_, n, err = dashboard.Monitor{}.Query(db).WhereIDs(ids).Inspect(b.Context())
				} else {
					_, n, err = catalog.Membership{}.Query(db).WhereIDs(pairs).Inspect(b.Context())
				}
				if err != nil || kind == "scalar" && n != len(ids) || kind == "pair" && n != 2*len(ids) {
					b.Fatal(n, err)
				}
			}
		})
	}
}

// membershipQuery uses a compound primary key on every driver.
func membershipQuery(t testing.TB, dialect orm.Dialect) catalog.MembershipQuery {
	t.Helper()
	pool := poolFor(t, dialect)
	if _, err := pool.Exec("CREATE TEMPORARY TABLE memberships(account_id BIGINT, tag_id VARCHAR(40), PRIMARY KEY(account_id,tag_id))"); err != nil {
		t.Fatal(err)
	}
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	return catalog.Membership{}.Query(db)
}

// BenchmarkKeyPairRead measures selection and hydration against a populated compound index.
func BenchmarkKeyPairRead(b *testing.B) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		b.Run(string(dialect), func(b *testing.B) {
			ctx := b.Context()
			q := membershipQuery(b, dialect)
			rows := make([]catalog.Membership, 4096)
			ids := make([]catalog.MembershipKey, 128)
			for i := range rows {
				rows[i] = catalog.Membership{AccountID: int64(i + 1), TagID: "a"}
			}
			for i := range ids {
				ids[i] = catalog.MembershipKey{AccountID: rows[i*32].AccountID, TagID: "a"}
			}
			if err := q.InsertMany(ctx, rows); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				got, err := q.WhereIDs(ids).All(ctx)
				if err != nil || len(got) != len(ids) {
					b.Fatal(len(got), err)
				}
			}
		})
	}
}

// TestWhereNot keeps tenant policy outside nested alternatives and guards empty exclusions.
func TestWhereNot(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO accounts(id,tenant_id,name,version) VALUES(1,1,'keep',1),(2,1,'skip',2),(3,2,'hidden',1)"); err != nil {
			t.Fatal(err)
		}
		q := catalog.Account{}.Query(db)
		c := catalog.Account{}.Columns()
		matches := q.WhereNot(q.WhereAny(q.Filter(c.Name.Like("s%")), q.Filter(c.Version.Gt(2))))
		rows, err := matches.All(t.Context())
		if err != nil || len(rows) != 1 || rows[0].Name != "keep" {
			t.Fatal(rows, err)
		}
		for _, empty := range []catalog.AccountQuery{q.WhereIDs(nil), q.Where("id IN ? OR id IN ?", []int64{}, []int64{}), q.WhereAny(q.Filter(c.ID.In()), q.WhereIDs(nil))} {
			all := q.WhereNot(empty)
			if n, err := all.Count(t.Context()); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			if _, err := all.Delete(t.Context()); err == nil {
				t.Fatal("negated empty set authorized a write")
			}
		}
		for _, bad := range []catalog.AccountQuery{q, q.Limit(1), q.Where("missing = ?", 1), q.OnlyDeleted().WhereID(1)} {
			if _, err := q.WhereNot(bad).Count(t.Context()); err == nil {
				t.Fatal("invalid branch accepted")
			}
		}
	})
}

// TestEmptyMembershipGuard checks that wrapping an empty selection cannot authorize a bulk write.
func TestEmptyMembershipGuard(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			db := orm.Open(pool, orm.Config{Dialect: dialect})
			q := dashboard.Monitor{}.Query(db)
			if err := q.InsertMany(ctx, []dashboard.Monitor{{Name: "one"}, {Name: "two"}}); err != nil {
				t.Fatal(err)
			}
			m, c := dashboard.Monitor{}.Columns(), dashboard.Check{}.Columns()
			child := dashboard.Check{}.Query(db).WhereIDs(nil)
			path := dashboard.Monitor{}.WithChecks().Filter(c.ID.In())
			empty := q.Filter(m.ID.InQuery(child, c.MonitorID))
			missing := q.WhereMissing(path)
			for label, all := range map[string]dashboard.MonitorQuery{
				"subquery": q.WhereNot(empty),
				"has":      q.WhereNot(q.WhereHas(path)),
				"missing":  missing,
				"or":       q.WhereAny(missing, q.WhereID(1)),
				"double":   q.WhereNot(q.WhereNot(missing)),
				"nested":   q.WhereNot(q.WhereAny(empty, q.WhereIDs(nil))),
			} {
				t.Run(label, func(t *testing.T) {
					if n, err := all.Count(ctx); err != nil || n != 2 {
						t.Fatal(n, err)
					}
					if n, err := all.Update(ctx, m.Enabled.Set(true)); err == nil || n != 0 {
						t.Fatalf("unrestricted update affected %d rows, got %v", n, err)
					}
					if n, err := all.Delete(ctx); err == nil || n != 0 {
						t.Fatalf("unrestricted delete affected %d rows, got %v", n, err)
					}
					if n, err := all.WhereID(1).Update(ctx, m.LastStatus.Set(label)); err != nil || n != 1 {
						t.Fatal(n, err)
					}
				})
			}

			if n, err := q.WhereAny(empty, q.WhereID(2)).Update(ctx, m.Name.Set("changed")); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			if n, err := q.WhereNot(missing).Count(ctx); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		})
	}
}

// TestEmptyMembershipPolicy ensures static write checks never erase a child's read policy.
func TestEmptyMembershipPolicy(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		db := orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect, Policy: func(_ context.Context, route orm.Route) ([]orm.Constraint, error) {
			if route.Table == "checks" {
				return nil, orm.ErrScope
			}
			return nil, nil
		}})
		q := dashboard.Monitor{}.Query(db)
		m := dashboard.Monitor{}.Columns()
		c := dashboard.Check{}.Columns()
		empty := m.ID.InQuery(dashboard.Check{}.Query(db).Filter(c.ID.In()), c.MonitorID)
		path := dashboard.Monitor{}.WithChecks().Filter(c.ID.In())
		for _, query := range []dashboard.MonitorQuery{
			q.Filter(m.ID.Eq(1).Or(empty).Or(m.ID.Eq(2))),
			q.Filter(m.ID.Eq(1).And(empty.And(m.ID.Eq(2)))),
			q.WhereMissing(path),
			q.WhereNot(q.WhereHas(path)),
			q.WhereNot(q.WhereIDs(nil).WhereHas(path)),
			q.WhereAny(q.WhereHas(path).WhereIDs(nil), q.WhereID(1)),
		} {
			if _, err := query.Count(t.Context()); !errors.Is(err, orm.ErrScope) {
				t.Fatal(err)
			}
			if _, err := query.WhereID(1).Delete(t.Context()); !errors.Is(err, orm.ErrScope) {
				t.Fatal("keyed delete bypassed the child policy", err)
			}
		}
	})
}

// TestWideConditions exercises several hundred matched pairs without nesting SQL once per pair.
func TestWideConditions(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			pool := poolFor(t, dialect)
			if _, err := pool.Exec("INSERT INTO monitors VALUES(1,'a',true,'up',1),(2,'b',false,'down',2),(3,'c',true,'up',2),(300,'z',true,'up',300)"); err != nil {
				t.Fatal(err)
			}
			q := dashboard.Monitor{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
			m := dashboard.Monitor{}.Columns()
			pairs := monitorPairs(300)
			allowed := m.ID.Ne(2)
			for id := int64(301); id < 600; id++ {
				allowed = m.ID.Ne(id).And(allowed)
			}
			filtered := q.Filter(pairs, allowed)
			stmt, count, err := filtered.Inspect(ctx)
			if err != nil || count != 900 || !strings.Contains(stmt, ") IN (") || strings.Contains(stmt, "((((") {
				t.Fatalf("expected flat groups with 900 parameters, got %d: %v", count, err)
			}
			rows, err := filtered.Sort(m.ID.Asc()).All(ctx)
			if err != nil || len(rows) != 2 || rows[0].ID != 1 || rows[1].ID != 300 {
				t.Fatal(rows, err)
			}
			other := dashboard.Check{}.Query(orm.Open(pool, orm.Config{Dialect: dialect}))
			foreign := m.ID.InQuery(other, dashboard.Check{}.Columns().MonitorID)
			for _, bad := range []orm.Condition[dashboard.Monitor]{
				pairs.Or(m.ID.NotIn()), allowed.And(m.ID.NotIn().And(m.ID.NotIn())),
				pairs.Or(m.ID.Eq(1).Or(foreign)), allowed.And(foreign.And(m.ID.Ne(1))),
			} {
				if n, err := q.Filter(bad).Delete(ctx); err == nil || n != 0 {
					t.Fatal(n, err)
				}
			}
			if n, err := q.Count(ctx); err != nil || n != 4 {
				t.Fatal(n, err)
			}
			if dialect == orm.SQLite {
				if n, err := q.Filter(monitorPairs(500)).Delete(ctx); err == nil || n != 0 {
					t.Fatal("admitted too many parameters", n, err)
				}
			}
			if _, err := pool.Exec("INSERT INTO monitors VALUES(4,'d',true,'up',1),(5,'e',true,'up',NULL),(6,'f',true,'down',1)"); err != nil {
				t.Fatal(err)
			}
			owner := m.OwnerID
			up := m.LastStatus.Eq("up").And(owner.Eq(1))
			match := up.Or(m.LastStatus.Eq("down").And(owner.Eq(2))).Or(up)
			if n, err := q.Filter(m.ID.Gt(0), match, m.Enabled.Eq(true)).Update(ctx, m.Enabled.Set(false)); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			// Crossed pairs stay enabled. The unknown owner matches neither IN nor NOT IN.
			unchanged, err := q.WhereNot(q.Filter(match)).Filter(m.Enabled.Eq(true)).Sort(m.ID.Asc()).All(ctx)
			if err != nil || len(unchanged) != 3 || unchanged[0].ID != 3 || unchanged[1].ID != 6 || unchanged[2].ID != 300 {
				t.Fatal(unchanged, err)
			}
			if n, err := q.Filter(m.Enabled.Eq(true), m.OwnerID.IsNull()).Count(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}

// monitorPairs models correlated membership on two columns outside a composite primary key.
func monitorPairs(n int64) orm.Condition[dashboard.Monitor] {
	m := dashboard.Monitor{}.Columns()
	owner := m.OwnerID
	match := m.ID.Eq(1).And(owner.Eq(1))
	for i := int64(2); i <= n; i++ {
		match = match.Or(m.ID.Eq(i).And(owner.Eq(i)))
	}
	return match
}

// BenchmarkConditionPairs includes construction and compilation without driver latency.
func BenchmarkConditionPairs(b *testing.B) {
	q := dashboard.Monitor{}.Query(orm.Open(poolFor(b, orm.SQLite), orm.Config{Dialect: orm.SQLite}))
	for _, tc := range []struct {
		name string
		n    int64
	}{{"two", 2}, {"page", 300}} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if _, args, err := q.Filter(monitorPairs(tc.n)).Inspect(ctx); err != nil || int64(args) != tc.n*2 {
					b.Fatal(args, err)
				}
			}
		})
	}
}
