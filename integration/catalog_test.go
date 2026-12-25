package integration_test

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"testing"
	"time"

	"goforj.dev/orm"
	"goforj.dev/orm/integration/catalog"
	"goforj.dev/sqlite"
)

//go:embed catalog/schema.sql
var schema string

// catalogDB isolates policy checks from the driver comparison fixture.
func catalogDB(t testing.TB) (*sql.DB, orm.DB) {
	t.Helper()
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if _, err := pool.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return pool, orm.Open(pool, orm.Config{Dialect: orm.SQLite, Policy: tenantPolicy}).Shard("1")
}

// catalogFor keeps server tables connection-local and preserves the catalog's generated keys.
func catalogFor(t testing.TB, dialect orm.Dialect) (*sql.DB, orm.DB) {
	t.Helper()
	if dialect == orm.SQLite {
		return catalogDB(t)
	}
	pool := poolFor(t, dialect)
	id := generatedKey(dialect)
	for _, stmt := range []string{
		"CREATE TEMPORARY TABLE accounts(id " + id + ", tenant_id BIGINT NOT NULL, name VARCHAR(120) NOT NULL, version BIGINT NOT NULL DEFAULT 1, deleted_at TIMESTAMP NULL, UNIQUE(tenant_id,name))",
		"CREATE TEMPORARY TABLE profiles(id " + id + ", account_id BIGINT UNIQUE, tenant_id BIGINT NOT NULL, description TEXT)",
		"CREATE TEMPORARY TABLE tags(id VARCHAR(120) PRIMARY KEY, tenant_id BIGINT NOT NULL, label TEXT)",
		"CREATE TEMPORARY TABLE memberships(account_id BIGINT, tag_id VARCHAR(120), PRIMARY KEY(account_id,tag_id))",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return pool, orm.Open(pool, orm.Config{Dialect: dialect, Policy: tenantPolicy}).Shard("1")
}

// tenantPolicy requires a known shard on every path, including the join model.
func tenantPolicy(_ context.Context, route orm.Route) ([]orm.Constraint, error) {
	if route.Shard != "1" && route.Shard != "2" {
		return nil, orm.ErrScope
	}
	switch route.Table {
	case "accounts", "profiles", "tags":
		tenant := int64(1)
		if route.Shard == "2" {
			tenant = 2
		}
		return []orm.Constraint{{Column: "tenant_id", Value: tenant}}, nil
	case "memberships":
		return nil, nil
	default:
		return nil, orm.ErrScope
	}
}

// TestVisibility covers nullable inverses, generated keys, scoped pivot edits and restoration.
func TestVisibility(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool, db := catalogFor(t, dialect)
		owner := catalog.Account{Name: "one", TenantID: 1}
		q := owner.Query(db)
		if err := q.Insert(ctx, &owner); err != nil {
			t.Fatal(err)
		}
		other := catalog.Account{Name: "two", TenantID: 2}
		if err := q.Insert(ctx, &other); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		if err := other.Query(db.Shard("2")).Insert(ctx, &other); err != nil {
			t.Fatal(err)
		}
		if _, err := q.ByID(ctx, other.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		mixed := []catalog.Account{{TenantID: 1, Name: "extra"}, {TenantID: 2, Name: "escape"}}
		if err := q.InsertManyWithoutIDs(ctx, mixed); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		if n, err := q.Count(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		profile := catalog.Profile{TenantID: 1, AccountID: &owner.ID}
		if err := profile.Query(db).Insert(ctx, &profile); err != nil {
			t.Fatal(err)
		}
		tags := catalog.Tag{}.Query(db)
		if err := tags.InsertMany(ctx, []catalog.Tag{{ID: "a", TenantID: 1}, {ID: "b", TenantID: 1}}); err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			"INSERT INTO tags VALUES ('hidden',2,'private')",
			"INSERT INTO memberships VALUES (1,'hidden')",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		p := owner.EditTags(db)
		if err := p.Attach(ctx, "a", "b", "b"); err != nil {
			t.Fatal(err)
		}
		if err := p.Replace(ctx, "hidden"); !errors.Is(err, orm.ErrScope) {
			t.Fatal(err)
		}
		key := catalog.MembershipKey{AccountID: owner.ID, TagID: "b"}
		if m, err := (catalog.Membership{}).Query(db).ByID(ctx, key); err != nil || m.TagID != "b" {
			t.Fatal(m, err)
		}
		m, err := q.WithProfile(catalog.Profile{}.WithAccount()).WithTags().ByID(ctx, owner.ID)
		if err != nil || len(m.Tags) != 2 || m.Profile == nil || m.Profile.Account == nil || m.Profile.Account.ID != owner.ID {
			t.Fatal(m, err)
		}
		if err := p.Detach(ctx, "a"); err != nil {
			t.Fatal(err)
		}
		if err := p.Replace(ctx, "a"); err != nil {
			t.Fatal(err)
		}
		m, err = q.WithTags().ByID(ctx, owner.ID)
		if err != nil || len(m.Tags) != 1 || m.Tags[0].ID != "a" {
			t.Fatal(m, err)
		}
		if err := p.Clear(ctx); err != nil {
			t.Fatal(err)
		}
		var left string
		if err := pool.QueryRow("SELECT tag_id FROM memberships").Scan(&left); err != nil || left != "hidden" {
			t.Fatal(left, err)
		}
		if n, err := q.WhereID(owner.ID).Delete(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if ok, err := q.Exists(ctx); ok || err != nil {
			t.Fatal(ok, err)
		}
		if err := p.Attach(ctx, "b"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		if n, err := q.WhereID(owner.ID).Update(ctx, catalog.AccountNameUpdate{Name: "bad"}); n != 0 || err != nil {
			t.Fatal(n, err)
		}
		if n, err := owner.Query(db.Shard("2")).WhereID(owner.ID).Restore(ctx); n != 0 || err != nil {
			t.Fatal(n, err)
		}
		if n, err := q.WhereID(owner.ID).Restore(ctx); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		if _, err := q.WhereID(owner.ID).Update(ctx, catalog.AccountNameUpdate{}); err != nil {
			t.Fatal(err)
		}
		if a, err := q.ByID(ctx, owner.ID); err != nil || a.Name != "" {
			t.Fatal(a, err)
		}
	})
}

// TestBatchedPaths holds query count proportional to chunks even with empty or filtered children.
func TestBatchedPaths(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		pool, db := catalogFor(t, dialect)
		owners := make([]catalog.Account, 502)
		for i := range owners {
			owners[i] = catalog.Account{TenantID: 1, Name: fmt.Sprint(i)}
		}
		if err := owners[0].Query(db).InsertManyWithoutIDs(ctx, owners); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec("INSERT INTO profiles(account_id,tenant_id) VALUES (1,2),(2,1),(NULL,1)"); err != nil {
			t.Fatal(err)
		}
		reads := 0
		db = orm.Open(pool, orm.Config{Dialect: dialect, Policy: tenantPolicy, Hooks: orm.Hooks{Before: func(_ context.Context, _ orm.DB, e orm.Event) error {
			if e.Operation == "select" {
				reads++
			}
			return nil
		}}}).Shard("1")
		rows, err := owners[0].Query(db).WithProfile().OrderByDesc("id").All(ctx)
		if err != nil || len(rows) != 502 || rows[501].Profile != nil || rows[500].Profile == nil || reads != 3 {
			t.Fatal(len(rows), reads, err)
		}
		rows2, err := catalog.Profile{}.Query(db).WithAccount().OrderByDesc("id").All(ctx)
		if err != nil || len(rows2) != 2 || rows2[0].Account != nil || rows2[1].Account == nil {
			t.Fatal(rows2, err)
		}
	})
}

// fanoutDB gives one owner more visible links than the SQLite parameter budget.
func fanoutDB(t testing.TB, dialect orm.Dialect) (*sql.DB, orm.DB, catalog.Account) {
	t.Helper()
	ctx := t.Context()
	pool, db := catalogFor(t, dialect)
	a := catalog.Account{TenantID: 1, Name: "large"}
	q := a.Query(db)
	if err := q.Insert(ctx, &a); err != nil {
		t.Fatal(err)
	}
	tags := make([]catalog.Tag, 1050)
	links := make([]catalog.Membership, len(tags))
	for i := range tags {
		id := fmt.Sprintf("t%04d", i)
		tags[i] = catalog.Tag{ID: id, TenantID: 1, Label: id}
		links[i] = catalog.Membership{TagID: id, AccountID: a.ID}
	}
	if err := tags[0].Query(db).InsertMany(ctx, tags); err != nil {
		t.Fatal(err)
	}
	if err := links[0].Query(db).InsertMany(ctx, links); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec("UPDATE tags SET tenant_id=2 WHERE id='t1049'"); err != nil {
		t.Fatal(err)
	}
	return pool, db, a
}

// BenchmarkLimitedTags measures a small visible result against a large pivot table.
func BenchmarkLimitedTags(b *testing.B) {
	_, db, a := fanoutDB(b, orm.SQLite)
	b.ReportAllocs()
	for b.Loop() {
		got, err := a.Query(db).With(a.WithTags().OrderByDesc("label").Limit(2)).ByID(b.Context(), a.ID)
		if err != nil || len(got.Tags) != 2 || got.Tags[0].ID != "t1048" || got.Tags[1].ID != "t1047" {
			b.Fatal(err, got)
		}
	}
}

// TestFanout checks global pivot ordering and grouped visibility beyond a single bind window.
func TestFanout(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		ctx := t.Context()
		_, db, a := fanoutDB(t, dialect)
		q := a.Query(db)
		got, err := q.With(a.WithTags().OrderByDesc("label").Limit(2)).First(ctx)
		if err != nil || len(got.Tags) != 2 || got.Tags[0].ID != "t1048" || got.Tags[1].ID != "t1047" {
			t.Fatal(err, got)
		}
		visible := orm.WhereSubquery(catalog.Membership{}.Query(db), "tag_id", catalog.Tag{}.Query(db), "id")
		totals, err := orm.RelatedAggregate[int64, int64](ctx, q, "id", visible, "account_id", "count", "tag_id")
		if err != nil || totals[a.ID] == nil || *totals[a.ID] != 1049 {
			t.Fatal(totals, err)
		}
		if _, err := q.WhereID(a.ID).Delete(ctx); err != nil {
			t.Fatal(err)
		}
		totals, err = orm.RelatedAggregate[int64, int64](ctx, q, "id", visible, "account_id", "count", "tag_id")
		if err != nil || len(totals) != 0 {
			t.Fatal(totals, err)
		}
	})
}

// TestAssignedKeys rejects missing IDs without publishing earlier rows in the same batch.
func TestAssignedKeys(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		q := catalog.Tag{}.Query(db)
		tags := []catalog.Tag{{ID: "one", TenantID: 1}, {TenantID: 1}}
		if err := q.InsertMany(ctx, tags); err == nil {
			t.Fatal("missing identity")
		}
		if n, err := q.Count(ctx); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	})
}

// TestScalarBinding prevents a missing compound key adapter from widening a write.
func TestScalarBinding(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		_, db := catalogFor(t, dialect)
		ctx := t.Context()
		row := catalog.Account{TenantID: 1, Name: "unchanged"}
		if err := row.Query(db).Insert(ctx, &row); err != nil {
			t.Fatal(err)
		}
		model := orm.Model[catalog.Account]{Name: "accounts", Columns: []string{"id", "tenant_id", "name"}, Keys: []string{"id", "tenant_id"}}
		wrap := func(b orm.Bound[catalog.Account, int64, catalog.AccountQuery]) catalog.AccountQuery {
			return catalog.AccountQuery{Bound: b}
		}
		q := orm.Bind(db, &model, nil, wrap)
		if err := q.UpdateOne(ctx, row.ID, catalog.AccountNameUpdate{Name: "incorrect"}); err == nil {
			t.Fatal("accepted incomplete key")
		}
		model.Keys = []string{"id"}
		if err := q.UpdateOne(ctx, row.ID, catalog.AccountNameUpdate{Name: "correct"}); err != nil {
			t.Fatal(err)
		}
		if got, err := row.Query(db).ByID(ctx, row.ID); err != nil || got.Name != "correct" {
			t.Fatal(got, err)
		}
	})
}

// TestSingleOwnerTags keeps both scopes in the SQL and preserves callback vetoes on the pivot.
func TestSingleOwnerTags(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := tagTables(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{
				"INSERT INTO accounts VALUES (1,1,'one',1,NULL),(2,1,'two',1,NULL)",
				"INSERT INTO tags VALUES ('a',1,'visible'),('b',1,'visible'),('c',2,'hidden'),('d',1,'different owner')",
				"INSERT INTO memberships VALUES (1,'a'),(1,'b'),(1,'c'),(2,'d')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			var events []orm.Event
			cfg := orm.Config{Dialect: dialect, Policy: tenantPolicy}
			cfg.Hooks.Observe = func(e orm.Event, _ time.Duration, _ error) { events = append(events, e) }
			owner := catalog.Account{}
			query := func() catalog.AccountQuery { return owner.Query(orm.Open(pool, cfg).Shard("1")) }
			got, err := query().With(owner.WithTags().OrderByDesc("id").Limit(1)).ByID(ctx, 1)
			if err != nil || len(got.Tags) != 1 || got.Tags[0].ID != "b" {
				t.Fatal(got, err)
			}
			if len(events) != 2 || events[0].Table != "tags" || events[0].Rows != 1 {
				t.Fatalf("expected one tag and one owner read: %+v", events)
			}
			cfg.Policy = func(ctx context.Context, r orm.Route) ([]orm.Constraint, error) {
				if r.Table == "memberships" {
					return []orm.Constraint{{Column: "tag_id", Value: "a"}}, nil
				}
				return tenantPolicy(ctx, r)
			}
			got, err = query().WithTags().ByID(ctx, 1)
			if err != nil || len(got.Tags) != 1 || got.Tags[0].ID != "a" {
				t.Fatal(got, err)
			}
			got, err = query().WithTags().ByID(ctx, 2)
			if err != nil || got.Tags != nil {
				t.Fatal(got, err)
			}
			cfg.Hooks.Before = func(_ context.Context, _ orm.DB, e orm.Event) error {
				if e.Table == "memberships" {
					return orm.ErrScope
				}
				return nil
			}
			if _, err := query().WithTags().ByID(ctx, 1); !errors.Is(err, orm.ErrScope) {
				t.Fatal(err)
			}
		})
	}
}

// tagTables isolates the relationship fixture on one connection on every server.
func tagTables(t testing.TB, dialect orm.Dialect) *sql.DB {
	t.Helper()
	pool := poolFor(t, dialect)

	for _, stmt := range []string{
		"CREATE TEMPORARY TABLE accounts (id BIGINT PRIMARY KEY, tenant_id BIGINT, name VARCHAR(40), version BIGINT, deleted_at TIMESTAMP NULL)",
		"CREATE TEMPORARY TABLE tags (id VARCHAR(40) PRIMARY KEY, tenant_id BIGINT, label VARCHAR(40))",
		"CREATE TEMPORARY TABLE memberships (account_id BIGINT, tag_id VARCHAR(40), PRIMARY KEY(account_id,tag_id))",
	} {
		if _, err := pool.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

// BenchmarkOwnerPages compares two visible tags per owner with shared and distinct targets.
func BenchmarkOwnerPages(b *testing.B) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		b.Run(string(dialect), func(b *testing.B) {
			for _, shared := range []bool{false, true} {
				name := "distinct"
				if shared {
					name = "shared"
				}
				b.Run(name, func(b *testing.B) {
					pool := tagTables(b, dialect)
					ctx := b.Context()
					db := orm.Open(pool, orm.Config{Dialect: dialect, Policy: tenantPolicy}).Shard("1")
					const ownerCount = 16
					tags := []catalog.Tag{}
					links := []catalog.Membership{}
					for i := range ownerCount {
						owner := int64(i + 1)
						if _, err := pool.Exec(fmt.Sprintf("INSERT INTO accounts VALUES (%d,1,'owner',1,NULL)", owner)); err != nil {
							b.Fatal(err)
						}
						for j := range 128 {
							id := fmt.Sprintf("tag%04d", i*128+j)
							if shared {
								id = fmt.Sprintf("tag%04d", j)
							}
							if !shared || i == 0 {
								tags = append(tags, catalog.Tag{ID: id, TenantID: 1, Label: fmt.Sprintf("%03d", j)})
							}
							links = append(links, catalog.Membership{AccountID: owner, TagID: id})
						}
					}
					if err := tags[0].Query(db).InsertMany(ctx, tags); err != nil {
						b.Fatal(err)
					}
					if err := links[0].Query(db).InsertMany(ctx, links); err != nil {
						b.Fatal(err)
					}
					a := catalog.Account{}
					b.ReportAllocs()
					for b.Loop() {
						got, err := a.Query(db).With(a.WithTags().OrderByDesc("label").Limit(2)).All(ctx)
						if err != nil || len(got) != ownerCount {
							b.Fatal(err, len(got))
						}
						for _, row := range got {
							if len(row.Tags) != 2 || row.Tags[0].Label != "127" || row.Tags[1].Label != "126" {
								b.Fatal(row)
							}
						}
					}
				})
			}
		})
	}
}

// TestOwnerPages exercises shared tags, sparse owners and nested loads on a single connection.
func TestOwnerPages(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			pool := tagTables(t, dialect)
			ctx := t.Context()
			for _, stmt := range []string{
				"INSERT INTO accounts VALUES (1,1,'one',1,NULL),(2,1,'two',1,NULL),(3,1,'three',1,NULL),(4,1,'four',1,NULL)",
				"INSERT INTO tags VALUES ('a',1,'top'),('b',1,'top'),('c',1,'top'),('d',1,'last'),('e',2,'zzz')",
				"INSERT INTO memberships VALUES (1,'a'),(1,'b'),(1,'c'),(1,'d'),(1,'e'),(2,'a'),(2,'c'),(2,'d'),(3,'e')",
			} {
				if _, err := pool.Exec(stmt); err != nil {
					t.Fatal(err)
				}
			}
			var events []orm.Event
			cfg := orm.Config{Dialect: dialect, Policy: tenantPolicy}
			cfg.Hooks.Observe = func(e orm.Event, _ time.Duration, _ error) { events = append(events, e) }
			owner := catalog.Account{}
			q := owner.Query(orm.Open(pool, cfg).Shard("1")).OrderBy("id")
			// The nested path records each selected target before the loader copies it to owners.
			visited := ""
			model := orm.Model[catalog.Membership]{Name: "memberships", Columns: []string{"tag_id"}, Bind: func(m *catalog.Membership, d []any) { d[0] = &m.TagID }}
			nested := orm.Related(&model, "tag_id", func(t *catalog.Tag) *string { return &t.ID }, func(m *catalog.Membership) *string { return &m.TagID }, func(t *catalog.Tag, links []catalog.Membership) {
				visited += t.ID
				t.Label = fmt.Sprint(len(links))
			})
			page := owner.WithTags(nested).OrderByDesc("label").Limit(2)
			got, err := q.WhereIDs([]int64{1, 2, 4}).With(page).All(ctx)
			if err != nil || len(got) != 3 || len(got[0].Tags) != 2 || len(got[1].Tags) != 2 || got[2].Tags != nil {
				t.Fatal(got, err)
			}
			if visited != "abc" || got[0].Tags[0].ID != "a" || got[0].Tags[1].ID != "b" || got[1].Tags[0].ID != "a" || got[1].Tags[1].ID != "c" || got[1].Tags[0].Label != "2" {
				t.Fatal(visited, got)
			}
			if len(events) != 4 || events[2].Table != "tags" || events[2].Rows != 3 {
				t.Fatalf("unexpected reads %+v", events)
			}
			events = nil
			visited = ""
			got, err = q.With(page).All(ctx)
			if err != nil || len(got) != 4 || got[2].Tags != nil || got[3].Tags != nil || visited != "abc" {
				t.Fatal(visited, got, err)
			}
			if len(events) != 4 || events[2].Rows != 4 {
				t.Fatalf("expected exhausted cursor %+v", events)
			}
			events = nil
			if err := owner.Query(orm.Open(pool, cfg).Shard("1")).With(owner.WithTags().Limit(0)).Load(ctx, got); err != nil || got[0].Tags != nil || len(events) != 1 {
				t.Fatal(got, events, err)
			}
			if err := q.WithTags().Each(ctx, func(catalog.Account) error { return nil }); err == nil {
				t.Fatal("streaming dropped requested paths")
			}
			invalid := owner.WithTags(nested.Where("missing = ?", 0)).Limit(2)
			if got, err := q.With(invalid).All(ctx); err == nil || got != nil {
				t.Fatal("invalid nested path exposed a partial page", got, err)
			}
			blocked := errors.New("read denied")
			for _, table := range []string{"memberships", "tags"} {
				cfg.Policy = func(ctx context.Context, r orm.Route) ([]orm.Constraint, error) {
					if r.Table == table {
						return nil, blocked
					}
					return tenantPolicy(ctx, r)
				}
				scoped := orm.Open(pool, cfg).Shard("1")
				if got, err := owner.Query(scoped).With(page).All(ctx); !errors.Is(err, blocked) || got != nil {
					t.Fatalf("%s failure exposed a partial page: %v %v", table, got, err)
				}
			}
			cfg.Policy = tenantPolicy
			cfg.Hooks.Before = func(_ context.Context, _ orm.DB, e orm.Event) error {
				if e.Table == "memberships" {
					return orm.ErrScope
				}
				return nil
			}
			if _, err := owner.Query(orm.Open(pool, cfg).Shard("1")).With(page).All(ctx); !errors.Is(err, orm.ErrScope) {
				t.Fatal(err)
			}
		})
	}
}

// TestSharedMemberships keeps each owner's ordered slice independent when a policy hides some links.
func TestSharedMemberships(t *testing.T) {
	eachDatabase(t, func(t *testing.T, dialect orm.Dialect) {
		pool, db := catalogFor(t, dialect)
		for _, stmt := range []string{
			"INSERT INTO accounts VALUES (1,1,'one',1,NULL),(2,1,'two',1,NULL),(3,1,'three',1,NULL)",
			"INSERT INTO tags VALUES ('a',1,'first'),('b',1,'second'),('c',2,'hidden')",
			"INSERT INTO memberships VALUES (1,'a'),(1,'b'),(1,'c'),(2,'a'),(3,'c')",
		} {
			if _, err := pool.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		a := catalog.Account{}
		rows, err := a.Query(db).OrderBy("id").With(a.WithTags().OrderBy("id")).All(t.Context())
		if err != nil || len(rows) != 3 || len(rows[0].Tags) != 2 || len(rows[1].Tags) != 1 || rows[2].Tags != nil {
			t.Fatal(rows, err)
		}
		if rows[0].Tags[0].ID != "a" || rows[0].Tags[1].ID != "b" {
			t.Fatal(rows[0].Tags)
		}
		rows[0].Tags[0].Label = "changed"
		rows[0].Tags = append(rows[0].Tags, catalog.Tag{})
		if got := rows[1].Tags[0]; got.ID != "a" || got.Label != "first" {
			t.Fatal(got)
		}
	})
}
