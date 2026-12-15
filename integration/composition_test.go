package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestChildPredicates reuses one filter for selection, loading and a scoped report.
func TestChildPredicates(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := poolFor(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{
				"INSERT INTO monitors(id,name,enabled,last_status) VALUES(1,'edge',true,'up'),(2,'off',false,'up'),(3,'other',true,'down')",
				"INSERT INTO checks VALUES (1,1,'down'),(2,1,'down'),(3,2,'down'),(4,3,'up'),(5,3,'down')",
				"CREATE TEMPORARY TABLE notes(id BIGINT PRIMARY KEY,owner_id BIGINT,owner_kind VARCHAR(32),body VARCHAR(32))",
				"INSERT INTO notes VALUES(1,1,'check','a'),(2,1,'check','a'),(3,2,'check','hidden'),(4,3,'check','a'),(5,4,'check','a'),(6,5,'monitor','a')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			reads := 0
			cfg := orm.Config{Dialect: dialect, Policy: func(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
				switch r.Table {
				case "monitors":
					return []orm.Constraint{{Column: "enabled", Value: true}}, nil
				case "notes":
					return []orm.Constraint{{Column: "body", Value: "a"}}, nil
				}
				return nil, nil
			}, Hooks: orm.Hooks{Before: func(context.Context, orm.DB, orm.Event) error { reads++; return nil }}}
			db := orm.Open(pool, cfg)
			m := dashboard.Monitor{}
			q := m.Query(db)
			notes := dashboard.Check{}.WithNotes()
			failed := m.WithChecks().Where("status = ?", "down")
			annotated := failed.WhereHas(notes)
			rows, err := q.WhereHas(annotated).With(annotated).All(ctx)
			if err != nil || len(rows) != 1 || rows[0].ID != 1 || len(rows[0].Checks) != 1 || rows[0].Checks[0].ID != 1 || rows[0].Checks[0].Notes != nil || reads != 2 {
				t.Fatal(rows, reads, err)
			}
			type report struct{ ID, Failures int64 }
			summary, err := orm.ProjectWith[report](ctx, q.OrderBy("id"), annotated.Count("Failures"))
			if err != nil || !slices.Equal(summary, []report{{1, 1}, {3, 0}}) || reads != 3 {
				t.Fatal(summary, reads, err)
			}
			loaded, err := q.With(m.WithChecks(notes).WhereHasAtLeast(notes, 2)).ByID(ctx, 1)
			if err != nil || len(loaded.Checks) != 1 || len(loaded.Checks[0].Notes) != 2 {
				t.Fatal(loaded, err)
			}
			missing, err := q.With(failed.WhereMissing(notes)).ByID(ctx, 1)
			if err != nil || len(missing.Checks) != 1 || missing.Checks[0].ID != 2 {
				t.Fatal(missing, err)
			}
			branch := q.WhereAny(q.WhereID(2), q.Where("name = ?", "edge").Where("id < ?", 2))
			groups := q.WhereAny(branch, q.Where("last_status = ?", "down")).Where("id > ?", 0)
			ids, err := orm.DistinctValues[int64](ctx, groups.OrderByDesc("id"), "id")
			if err != nil || !slices.Equal(ids, []int64{3, 1}) {
				t.Fatal(ids, err)
			}
			name, err := orm.Value[string](ctx, groups.OrderBy("id"), "name")
			if err != nil || name != "edge" {
				t.Fatal(name, err)
			}
			if n, err := groups.Update(ctx, dashboard.Status{LastStatus: "idle"}); err != nil || n != 2 {
				t.Fatal(n, err)
			}
			states, err := orm.DistinctValues[string](ctx, q, "last_status")
			if err != nil || !slices.Equal(states, []string{"idle"}) {
				t.Fatal(states, err)
			}
		})
	}
}

// TestReadGuards prevents incomplete groups or query modifiers from broadening a write.
func TestReadGuards(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		db := orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect})
		m := dashboard.Monitor{}
		q := m.Query(db)
		for i, bad := range []dashboard.MonitorQuery{
			q.WhereAny(), q.WhereAny(nil), q.WhereAny(q), q.WhereAny(q.WhereID(1).Limit(1)), q.WhereAny(m.Query(db.Shard("other")).WhereID(1)),
			q.WhereAny(q.Where("bad = ?", 1)), q.WhereAny(q.WhereNotIn("id", []int64{})), q.OnlyDeleted(),
			q.SkipLocked(), q.NoWait(), q.ForUpdate().SkipLocked(),
			q.WhereHas(m.WithChecks().WhereHasAtLeast(dashboard.Check{}.WithNotes(), 0)),
			q.WhereHas(m.WithChecks().WhereMissing(nil)),
		} {
			if _, err := bad.WhereID(1).Delete(ctx); err == nil {
				t.Fatal(i)
			}
		}
		if _, err := orm.Value[string](ctx, q.Limit(0), "name"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if _, err := orm.Value[string](ctx, q, "unknown"); err == nil {
			t.Fatal("invalid scalar")
		}
		if _, err := orm.DistinctValues[string](ctx, q.OrderBy("id"), "name"); err == nil {
			t.Fatal("invalid distinct order")
		}
	})
}

// TestDeletedReads keeps the tenant constraint active across a recycle bin and restoration.
func TestDeletedReads(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool, db := catalogFor(t, dialect)
		if _, err := pool.Exec("INSERT INTO accounts VALUES(1,1,'mine',1,CURRENT_TIMESTAMP),(2,2,'other',1,CURRENT_TIMESTAMP),(3,1,'live',1,NULL)"); err != nil {
			t.Fatal(err)
		}
		q := catalog.Account{}.Query(db)
		bin := q.OnlyDeleted()
		rows, err := bin.WithTags().All(ctx)
		if err != nil || len(rows) != 1 || rows[0].ID != 1 {
			t.Fatal(rows, err)
		}
		if err := bin.WithTags().Load(ctx, rows); err != nil {
			t.Fatal(err)
		}
		if _, err := bin.WhereID(1).Delete(ctx); err == nil {
			t.Fatal("deleted scope accepted a write")
		}
		if _, err := bin.WhereAny(q.WhereID(3)).Count(ctx); err == nil {
			t.Fatal("mixed visibility")
		}
		if n, err := bin.WhereIDs([]int64{1, 2}).Restore(ctx); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if n, err := q.Count(ctx); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

// TestRoutedComposition keeps the graph and its observers on one resolved reader.
func TestRoutedComposition(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		east := poolFor(t, dialect)
		west := poolFor(t, dialect)
		for shard, p := range map[string]*sql.DB{"east": east, "west": west} {
			for _, stmt := range []string{
				"CREATE TEMPORARY TABLE " + shard + "_monitors AS SELECT * FROM monitors",
				"CREATE TEMPORARY TABLE " + shard + "_checks AS SELECT * FROM checks",
				"INSERT INTO " + shard + "_monitors VALUES(1,'" + shard + "',true,'up',NULL)",
				"INSERT INTO " + shard + "_checks VALUES(1,1,'" + shard + "')",
			} {
				if _, err := p.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
		}
		type spanKey struct{}
		var routes, events []string
		config := orm.Config{Dialect: dialect, Resolve: func(_ context.Context, r orm.Route) (*sql.DB, error) {
			if r.Write || r.Table != "monitors" {
				return nil, orm.ErrScope
			}
			routes = append(routes, r.Shard)
			if r.Shard == "east" {
				return east, nil
			}
			return west, nil
		}, Table: func(shard, name string) (string, error) { return shard + "_" + name, nil },
			Observers: []orm.Observer{func(ctx context.Context, e orm.Event) (context.Context, func(orm.Event, time.Duration, bool)) {
				if e.Table == "checks" && ctx.Value(spanKey{}) != "monitors" {
					t.Fatal("child span lost its parent")
				}
				return context.WithValue(ctx, spanKey{}, e.Table), func(end orm.Event, _ time.Duration, ok bool) {
					if !ok || end.Rows != 1 {
						t.Fatal(end, ok)
					}
					events = append(events, end.Shard+"/"+end.Table)
				}
			}}}
		db := orm.Open(nil, config)
		m := dashboard.Monitor{}
		for _, shard := range []string{"west", "east"} {
			path := m.WithChecks().Where("status = ?", shard)
			got, err := m.Query(db.Shard(shard)).WhereHas(path).With(path).First(ctx)
			if err != nil || got.Name != shard || len(got.Checks) != 1 || got.Checks[0].Status != shard {
				t.Fatal(got, err)
			}
		}
		if !slices.Equal(routes, []string{"west", "east"}) || !slices.Equal(events, []string{"west/checks", "west/monitors", "east/checks", "east/monitors"}) {
			t.Fatal(routes, events)
		}
	})
}

// TestScopedGraphMatrix checks that neither parent nor child paging consumes a hidden row.
func TestScopedGraphMatrix(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		for _, stmt := range []string{
			"INSERT INTO accounts VALUES (1,2,'foreign',1,NULL),(2,1,'old',1,'2026-01-01'),(3,1,'first',1,NULL),(4,1,'second',1,NULL)",
			"INSERT INTO tags VALUES ('a',2,'visible'),('b',1,'other'),('c',1,'visible'),('d',1,'visible')",
			"INSERT INTO memberships VALUES (1,'c'),(2,'c'),(3,'a'),(3,'b'),(3,'c'),(3,'d'),(4,'a'),(4,'d')",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		a, tag := catalog.Account{}.Columns(), catalog.Tag{}.Columns()
		for mask := 0; mask < 16; mask++ {
			deleted, page, filter, limit := mask&1 != 0, mask&2 != 0, mask&4 != 0, mask&8 != 0
			q := catalog.Account{}.Query(db)
			ids := []int64{3, 4}
			if deleted {
				q = q.OnlyDeleted()
				ids = []int64{2}
			}
			if page {
				q = q.Limit(1)
				ids = ids[:1]
			}
			path := catalog.Account{}.WithTags().Sort(tag.ID.Asc())
			if filter {
				path = path.Filter(tag.Label.Eq("visible"))
			}
			if limit {
				path = path.Limit(1)
			}
			rows, err := q.With(path).Sort(a.ID.Asc()).All(t.Context())
			if err != nil || len(rows) != len(ids) {
				t.Fatalf("case %04b returned %v, error %v", mask, rows, err)
			}
			for i, row := range rows {
				want := map[int64]string{2: "c", 3: "bcd", 4: "d"}[ids[i]]
				if filter && ids[i] == 3 {
					want = "cd"
				}
				if limit {
					want = want[:1]
				}
				var got string
				for _, child := range row.Tags {
					got += child.ID
				}
				if row.ID != ids[i] || got != want {
					t.Fatalf("case %04b got owner %d with %s, want %d with %s", mask, row.ID, got, ids[i], want)
				}
			}
		}
	})
}
