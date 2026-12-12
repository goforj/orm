package integration_test

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"testing"

	"github.com/goforj/orm/native"
	"github.com/goforj/orm/native/integration/catalog"
)

//go:embed catalog/schema.sql
var schema string

// catalogDB isolates policy checks from the driver comparison fixture.
func catalogDB(t *testing.T) (*sql.DB, native.DB) {
	t.Helper()
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	if _, err := pool.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return pool, native.Open(pool, native.Config{Dialect: native.SQLite, Policy: tenantPolicy}).Shard("1")
}

// tenantPolicy requires a known shard on every path, including the join model.
func tenantPolicy(_ context.Context, route native.Route) ([]native.Constraint, error) {
	if route.Shard != "1" && route.Shard != "2" {
		return nil, native.ErrScope
	}
	switch route.Table {
	case "accounts", "profiles", "tags":
		tenant := int64(1)
		if route.Shard == "2" {
			tenant = 2
		}
		return []native.Constraint{{Column: "tenant_id", Value: tenant}}, nil
	case "memberships":
		return nil, nil
	default:
		return nil, native.ErrScope
	}
}

// TestVisibility covers nullable inverses, generated keys, scoped pivot edits and restoration.
func TestVisibility(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)
	owner := catalog.Account{Name: "one", TenantID: 1}
	q := owner.Query(db)
	if err := q.Insert(ctx, &owner); err != nil {
		t.Fatal(err)
	}
	other := catalog.Account{Name: "two", TenantID: 2}
	if err := q.Insert(ctx, &other); !errors.Is(err, native.ErrScope) {
		t.Fatal(err)
	}
	if err := other.Query(db.Shard("2")).Insert(ctx, &other); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ByID(ctx, other.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	mixed := []catalog.Account{{TenantID: 1, Name: "extra"}, {TenantID: 2, Name: "escape"}}
	if err := q.InsertManyWithoutIDs(ctx, mixed); !errors.Is(err, native.ErrScope) {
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
	if _, err := pool.Exec("INSERT INTO tags VALUES ('hidden',2,'private');INSERT INTO memberships VALUES (1,'hidden')"); err != nil {
		t.Fatal(err)
	}
	p := owner.EditTags(db)
	if err := p.Attach(ctx, "a", "b", "b"); err != nil {
		t.Fatal(err)
	}
	if err := p.Replace(ctx, "hidden"); !errors.Is(err, native.ErrScope) {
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
}

// TestBatchedPaths holds query count proportional to chunks even with empty or filtered children.
func TestBatchedPaths(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)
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
	db = native.Open(pool, native.Config{Dialect: native.SQLite, Policy: tenantPolicy, Hooks: native.Hooks{Before: func(_ context.Context, _ native.DB, e native.Event) error {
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
}

// TestFanout checks global pivot ordering and grouped visibility beyond a single bind window.
func TestFanout(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)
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
	got, err := q.With(a.WithTags().OrderByDesc("label").Limit(2)).First(ctx)
	if err != nil || len(got.Tags) != 2 || got.Tags[0].ID != "t1048" || got.Tags[1].ID != "t1047" {
		t.Fatal(err, got)
	}
	visible := native.WhereSubquery(links[0].Query(db), "tag_id", tags[0].Query(db), "id")
	totals, err := native.RelatedAggregate[int64, int64](ctx, q, "id", visible, "account_id", "count", "tag_id")
	if err != nil || totals[a.ID] == nil || *totals[a.ID] != 1049 {
		t.Fatal(totals, err)
	}
	if _, err := q.WhereID(a.ID).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	totals, err = native.RelatedAggregate[int64, int64](ctx, q, "id", visible, "account_id", "count", "tag_id")
	if err != nil || len(totals) != 0 {
		t.Fatal(totals, err)
	}
}

// TestAssignedKeys rejects missing IDs without publishing earlier rows in the same batch.
func TestAssignedKeys(t *testing.T) {
	_, db := catalogDB(t)
	ctx := t.Context()
	q := catalog.Tag{}.Query(db)
	tags := []catalog.Tag{{ID: "one", TenantID: 1}, {TenantID: 1}}
	if err := q.InsertMany(ctx, tags); err == nil {
		t.Fatal("missing identity")
	}
	if n, err := q.Count(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestScalarBinding prevents a missing compound key adapter from widening a write.
func TestScalarBinding(t *testing.T) {
	_, db := catalogDB(t)
	ctx := t.Context()
	row := catalog.Account{TenantID: 1, Name: "unchanged"}
	if err := row.Query(db).Insert(ctx, &row); err != nil {
		t.Fatal(err)
	}
	model := native.Model[catalog.Account]{Name: "accounts", Columns: []string{"id", "tenant_id", "name"}, Keys: []string{"id", "tenant_id"}}
	wrap := func(b native.Bound[catalog.Account, int64, catalog.AccountQuery]) catalog.AccountQuery {
		return catalog.AccountQuery{Bound: b}
	}
	q := native.Bind(db, &model, nil, wrap)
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
}
