package integration_test

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"goforj.dev/orm"
	"goforj.dev/orm/dashboard"
	"goforj.dev/orm/integration/catalog"
)

// TestCookbookReads checks the README against a graph with ties, a nullable owner and an empty branch.
func TestCookbookReads(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			cookbookReads(t, dialect)
		})
	}
}

// cookbookReads runs the same README operations with each driver's parameter and scan rules.
func cookbookReads(t *testing.T, dialect orm.Dialect) {
	ctx := t.Context()
	pool := poolFor(t, dialect)
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	for _, stmt := range []string{
		"INSERT INTO monitors VALUES (1,'Checkout',true,'down',9),(2,'Search',true,'up',NULL),(3,'Worker',false,'idle',NULL)",
		"INSERT INTO checks VALUES (1,1,'up'),(2,1,'down'),(3,1,'down'),(4,2,'up')",
		"CREATE TEMPORARY TABLE notes(id INTEGER PRIMARY KEY,owner_id INTEGER,owner_kind TEXT,body TEXT)",
		"INSERT INTO notes VALUES(1,3,'check','timeout'),(2,1,'monitor','primary')",
	} {
		if _, err := pool.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	// readme:begin models
	monitors := dashboard.Monitor{}.Query(db)
	checks := dashboard.Check{}.Query(db)
	m := dashboard.Monitor{}.Columns()
	c := dashboard.Check{}.Columns()
	active := monitors.Filter(m.Enabled.Eq(true))
	failed := checks.Filter(c.Status.Eq("down"))
	// readme:end models

	// readme:begin scope
	outages := func(q dashboard.MonitorQuery) dashboard.MonitorQuery {
		return q.Filter(m.LastStatus.Eq("down"))
	}
	offline, err := outages(active).All(ctx)
	// readme:end scope
	if err != nil || len(offline) != 1 || offline[0].Name != "Checkout" {
		t.Fatal(offline, err)
	}

	// readme:begin key
	checkout, err := active.ByID(ctx, 1)
	// readme:end key
	if err != nil || checkout.Name != "Checkout" {
		t.Fatalf("key failed, error %v", err)
	}

	// readme:begin first
	latest, err := failed.Sort(c.ID.Desc()).First(ctx)
	// readme:end first
	if err != nil || latest.ID != 3 {
		t.Fatalf("first failed, error %v", err)
	}

	// readme:begin ids
	ids := []int64{1, 2}
	rows, err := monitors.WhereIDs(ids).Sort(m.Name.Asc()).All(ctx)
	// readme:end ids
	if err != nil || len(rows) != 2 || rows[1].Name != "Search" {
		t.Fatalf("ids failed, error %v", err)
	}

	// readme:begin exists
	found, err := failed.Filter(c.MonitorID.Eq(checkout.ID)).Exists(ctx)
	// readme:end exists
	if err != nil || !found {
		t.Fatalf("exists failed, error %v", err)
	}

	// readme:begin count
	total, err := failed.Count(ctx)
	// readme:end count
	if err != nil || total != 2 {
		t.Fatalf("count failed, error %v", err)
	}

	// readme:begin predicates
	matches, err := active.
		WhereAny(
			monitors.Filter(m.ID.Between(1, 2), orm.Like(m.Name, "Che%")),
			monitors.Filter(m.OwnerID.IsNull()),
		).
		Filter(m.LastStatus.NotIn("idle", "paused")).
		All(ctx)
	// readme:end predicates
	if err != nil || len(matches) != 2 {
		t.Fatalf("predicates failed, error %v", err)
	}

	// readme:begin expressions
	named, err := monitors.
		Filter(orm.Compare(m.ID, orm.LT, m.OwnerID),
			orm.Lower(orm.Trim(m.Name)).Eq("checkout")).
		Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc()).
		All(ctx)
	// readme:end expressions
	if err != nil || len(named) != 1 || named[0].ID != 1 {
		t.Fatalf("expressions failed, error %v", err)
	}

	// readme:begin nullorder
	effective := orm.Coalesce(m.OwnerID, m.ID)
	sorted, err := active.Sort(effective.Asc(), m.ID.Asc()).All(ctx)
	// readme:end nullorder
	if err != nil || len(sorted) != 2 || sorted[0].ID != 2 {
		t.Fatal(sorted, err)
	}

	// readme:begin inspect
	statement, arguments, err := active.Filter(m.ID.NotIn(2, 3)).Inspect(ctx)
	// readme:end inspect
	if err != nil || statement == "" || arguments != 3 {
		t.Fatalf("inspect failed, error %v", err)
	}

	// readme:begin page
	page, count, err := active.Sort(m.ID.Asc()).Offset(1).Limit(1).AllWithCount(ctx)
	// readme:end page
	if err != nil || count != 2 || len(page) != 1 || page[0].ID != 2 {
		t.Fatalf("page failed, error %v", err)
	}

	// readme:begin cursor
	ordered := active.Sort(m.ID.Asc()).Limit(1)
	part, more, err := ordered.PageAfter(ctx, nil)
	if err == nil && more {
		part, more, err = ordered.PageAfter(ctx, &part[len(part)-1])
	}
	// readme:end cursor
	if err != nil || len(part) != 1 || part[0].ID != 2 || more {
		t.Fatalf("cursor failed, error %v", err)
	}
	var names []string

	// readme:begin each
	err = active.Sort(m.ID.Asc()).Each(ctx, func(row dashboard.Monitor) error {
		names = append(names, row.Name)
		return nil
	})
	// readme:end each
	if err != nil || !slices.Equal(names, []string{"Checkout", "Search"}) {
		t.Fatalf("each failed, error %v", err)
	}

	// readme:begin batches
	processed := 0
	err = monitors.Batches(ctx, 2, func(batch []dashboard.Monitor) error {
		processed += len(batch)
		return nil
	})
	// readme:end batches
	if err != nil || processed != 3 {
		t.Fatalf("batches failed, error %v", err)
	}

	// readme:begin graph
	graph, err := monitors.
		WithNotes().
		WithChecks(dashboard.Check{}.WithNotes()).
		ByID(ctx, checkout.ID)
	// readme:end graph
	if err != nil || len(graph.Notes) != 1 || len(graph.Checks) != 3 {
		t.Fatalf("nested failed, error %v", err)
	}
	notes := 0
	for _, check := range graph.Checks {
		notes += len(check.Notes)
	}
	if notes != 1 {
		t.Fatal(notes)
	}

	// readme:begin preload
	down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
	withLatest, err := active.With(down.Sort(c.ID.Desc()).Limit(1)).
		Sort(m.ID.Asc()).All(ctx)
	// readme:end preload
	if err != nil || len(withLatest) != 2 || len(withLatest[0].Checks) != 1 || withLatest[0].Checks[0].ID != 3 || len(withLatest[1].Checks) != 0 {
		t.Fatalf("preload failed, error %v", err)
	}

	// readme:begin has
	unhealthy, err := active.WhereHasAtLeast(down, 2).With(down).All(ctx)
	// readme:end has
	if err != nil || len(unhealthy) != 1 || len(unhealthy[0].Checks) != 2 {
		t.Fatalf("has failed, error %v", err)
	}

	// readme:begin missing
	untested, err := monitors.WhereMissing(dashboard.Monitor{}.WithChecks()).All(ctx)
	// readme:end missing
	if err != nil || len(untested) != 1 || untested[0].ID != 3 {
		t.Fatalf("missing failed, error %v", err)
	}

	// readme:begin public
	public := active.Filter(orm.NotLike(m.Name, "internal-%"))
	incidents, err := public.WhereHas(down).
		Sort(m.ID.Desc()).Limit(32).
		WithChecks().All(ctx)
	// readme:end public
	if err != nil || len(incidents) != 1 || incidents[0].Name != "Checkout" || len(incidents[0].Checks) != 3 {
		t.Fatal(incidents, err)
	}
	excluded, err := active.Filter(orm.NotLike(orm.Lower(m.Name), "check%")).WhereHas(down).All(ctx)
	if err != nil || len(excluded) != 0 {
		t.Fatal(excluded, err)
	}

	// readme:begin hasnested
	annotated := down.WhereHas(dashboard.Check{}.WithNotes())
	flagged, err := monitors.WhereHas(annotated).All(ctx)
	// readme:end hasnested
	if err != nil || len(flagged) != 1 || flagged[0].ID != 1 || len(flagged[0].Checks) != 0 {
		t.Fatalf("hasnested failed, error %v", err)
	}

	// readme:begin membership
	affected, err := active.Filter(orm.InQuery(m.ID, failed, c.MonitorID)).All(ctx)
	// readme:end membership
	if err != nil || len(affected) != 1 || affected[0].ID != 1 {
		t.Fatalf("membership failed, error %v", err)
	}

	// readme:begin inner
	type Service struct{ Name string }
	type Failure struct{ Status string }
	pairs, err := orm.JoinAs[Service, Failure](ctx, active, "id", failed, "monitor_id")
	// readme:end inner
	if err != nil || len(pairs) != 2 || pairs[0].Left.Name != "Checkout" || pairs[0].Right.Status != "down" {
		t.Fatalf("inner failed, error %v", err)
	}

	// readme:begin left
	type OptionalCheck struct {
		ID     *int64
		Status *string
	}
	allPairs, err := orm.LeftJoinAs[Service, OptionalCheck](ctx, active, m.ID, failed, c.MonitorID)
	// readme:end left
	if err != nil || len(allPairs) != 3 {
		t.Fatalf("left failed, error %v", err)
	}
	missing := 0
	for _, pair := range allPairs {
		if pair.Right.ID == nil {
			missing++
		}
	}
	if missing != 1 {
		t.Fatal(missing)
	}

	// readme:begin project
	type Card struct {
		ID   int64
		Name string
	}
	cards, err := orm.ProjectWith[Card](ctx, active.Sort(m.ID.Asc()))
	// readme:end project
	if err != nil || len(cards) != 2 || cards[0].Name != "Checkout" {
		t.Fatalf("project failed, error %v", err)
	}

	// readme:begin alias
	type Label struct {
		Title string
		Owner int64
	}
	var label Label
	labels, err := orm.ProjectWith[Label](ctx, active.Sort(m.ID.Asc()),
		orm.SelectAs(orm.Upper(m.Name), &label, &label.Title),
		orm.OrDefault(m.OwnerID, int64(0), &label, &label.Owner))
	// readme:end alias
	if err != nil || len(labels) != 2 || labels[0].Title != "CHECKOUT" || labels[1].Owner != 0 {
		t.Fatalf("alias failed, error %v", err)
	}

	// readme:begin value
	name, err := orm.Value[string](ctx, monitors.WhereID(1), "name")
	// readme:end value
	if err != nil || name != "Checkout" {
		t.Fatalf("value failed, error %v", err)
	}

	// readme:begin pluck
	statuses, err := orm.Pluck[string](ctx, checks.Sort(c.ID.Asc()), "status")
	// readme:end pluck
	if err != nil || !slices.Equal(statuses, []string{"up", "down", "down", "up"}) {
		t.Fatalf("pluck failed, error %v", err)
	}

	// readme:begin distinct
	unique, err := orm.DistinctValues[string](ctx, checks, "status")
	// readme:end distinct
	if err != nil || len(unique) != 2 {
		t.Fatalf("distinct failed, error %v", err)
	}

	// readme:begin scalar
	lastID, err := orm.Aggregate[int64](ctx, failed, "MAX", "id")
	// readme:end scalar
	if err != nil || lastID == nil || *lastID != 3 {
		t.Fatalf("scalar failed, error %v", err)
	}

	// readme:begin nullagg
	type Distinct struct{ Owners int64 }
	var result Distinct
	distinct, err := orm.GroupBy(active, &result).CountDistinct(m.OwnerID, &result.Owners).All(ctx)
	// readme:end nullagg
	if err != nil || len(distinct) != 1 || distinct[0].Owners != 1 {
		t.Fatal(distinct, err)
	}

	// readme:begin parent
	type Health struct {
		Name     string
		Failures int64
	}
	health, err := orm.ProjectWith[Health](ctx, active.Sort(m.ID.Asc()), down.Count("Failures"))
	// readme:end parent
	if err != nil || len(health) != 2 || health[0].Failures != 2 || health[1].Failures != 0 {
		t.Fatal(health, err)
	}

	// readme:begin presence
	type Alert struct {
		Name        string
		HasFailures bool
	}
	alerts, err := orm.ProjectWith[Alert](ctx, active.Sort(m.ID.Asc()), down.Exists("HasFailures"))
	// readme:end presence
	if err != nil || len(alerts) != 2 || !alerts[0].HasFailures || alerts[1].HasFailures {
		t.Fatal(alerts, err)
	}

	// readme:begin rank
	ranked, err := failed.GroupBy(c.MonitorID).
		HavingAtLeast(2).
		OrderByCountDesc().
		Limit(32).
		Count(ctx)
	// readme:end rank
	if err != nil || len(ranked) != 1 || ranked[0].Key.MonitorID != 1 || ranked[0].Count != 2 {
		t.Fatalf("rank failed, error %v", err)
	}

	// readme:begin multiple
	totals, err := checks.GroupBy(c.MonitorID, c.Status).Count(ctx)
	// readme:end multiple
	if err != nil || len(totals) != 3 {
		t.Fatalf("multiple failed, error %v", err)
	}

	// readme:begin summary
	type Summary struct {
		MonitorID                      int64
		Total, States, FirstID, LastID int64
	}
	var r Summary
	report, err := orm.GroupBy(checks, &r).
		Count(&r.Total).
		CountDistinct(c.Status, &r.States).
		Min(orm.As(c.ID, &r.FirstID)).
		Max(orm.As(c.ID, &r.LastID)).
		Having(orm.Gte(&r.Total, 2)).
		Sort(orm.Desc(&r.Total), orm.Asc(&r.MonitorID)).
		All(ctx)
	// readme:end summary
	if err != nil || len(report) != 1 || report[0] != (Summary{1, 3, 2, 1, 3}) {
		t.Fatalf("summary failed, error %v", err)
	}

	// readme:begin relatedagg
	lastFailures, err := orm.RelatedAggregate[int64, int64](ctx,
		active, "id", failed, "monitor_id", "MAX", "id")
	// readme:end relatedagg
	if err != nil || len(lastFailures) != 1 || lastFailures[1] == nil || *lastFailures[1] != 3 {
		t.Fatalf("relatedagg failed, error %v", err)
	}
}

// TestCookbookWrites checks stored values after selected updates, bulk edits and conflicts.
func TestCookbookWrites(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.SQLite, orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			cookbookWrites(t, dialect)
		})
	}
}

// cookbookWrites runs the same README operations with each driver's parameter and scan rules.
func cookbookWrites(t *testing.T, dialect orm.Dialect) {
	ctx := t.Context()
	pool := poolFor(t, dialect)
	db := orm.Open(pool, orm.Config{Dialect: dialect})
	monitors := dashboard.Monitor{}.Query(db)
	checks := dashboard.Check{}.Query(db)
	m := dashboard.Monitor{}.Columns()
	owner := int64(9)

	// readme:begin many
	batch := []dashboard.Monitor{
		{Name: "Checkout", Enabled: true, OwnerID: &owner},
		{Name: "Search", Enabled: true, OwnerID: &owner},
	}
	err := monitors.InsertMany(ctx, batch)
	// readme:end many
	if err != nil || batch[0].ID == 0 || batch[1].ID == 0 {
		t.Fatalf("many failed, error %v", err)
	}

	// readme:begin child
	check, err := orm.InsertRelated(ctx, monitors, batch[0].ID,
		dashboard.Monitor{}.WithChecks(), dashboard.Check{Status: "down"})
	// readme:end child
	if err != nil || check.MonitorID != batch[0].ID {
		t.Fatalf("child failed, error %v", err)
	}

	// readme:begin noids
	err = checks.InsertManyWithoutIDs(ctx, []dashboard.Check{
		{MonitorID: batch[0].ID, Status: "up"},
		{MonitorID: batch[1].ID, Status: "up"},
	})
	// readme:end noids
	if err != nil {
		t.Fatalf("noids failed, error %v", err)
	}

	// readme:begin selected
	ids := []int64{batch[0].ID, batch[1].ID}
	changed, err := monitors.WhereIDs(ids).
		Select(m.Enabled, m.OwnerID).
		Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil})
	// readme:end selected
	if err != nil || changed != 2 {
		t.Fatalf("selected failed, error %v", err)
	}
	stored, err := monitors.ByID(ctx, ids[0])
	if err != nil || stored.Name != "Checkout" || stored.Enabled || stored.OwnerID != nil {
		t.Fatal(stored, err)
	}

	// readme:begin one
	err = monitors.UpdateOne(ctx, ids[0], m.LastStatus.Set("down"))
	// readme:end one
	if err != nil {
		t.Fatalf("one failed, error %v", err)
	}

	// readme:begin eachupdate
	edited, err := monitors.UpdateEach(ctx,
		monitors.Edit(ids[0], m.Enabled.Set(true)),
		monitors.Edit(ids[1], m.LastStatus.Set("up")),
	)
	// readme:end eachupdate
	if err != nil || edited != 2 {
		t.Fatalf("eachupdate failed, error %v", err)
	}

	// readme:begin save
	current, err := monitors.ByID(ctx, ids[0])
	if err == nil {
		current.LastStatus = "up"
		err = monitors.Save(ctx, &current)
	}
	// readme:end save
	if err != nil {
		t.Fatalf("save failed, error %v", err)
	}

	// readme:begin findcreate
	service, err := monitors.FindOrCreate(ctx,
		dashboard.Monitor{Name: "Checkout", Enabled: false}, "name")
	// readme:end findcreate
	if err != nil || service.ID != ids[0] || !service.Enabled {
		t.Fatalf("findcreate failed, error %v", err)
	}

	// readme:begin ignore
	incoming := []dashboard.Monitor{{Name: "Checkout"}, {Name: "Worker"}}
	err = monitors.InsertOrIgnore(ctx, incoming, "name")
	// readme:end ignore
	if err != nil {
		t.Fatalf("ignore failed, error %v", err)
	}
	if n, err := monitors.Count(ctx); err != nil || n != 3 {
		t.Fatal(n, err)
	}

	// readme:begin upsert
	err = monitors.Upsert(ctx, incoming, orm.Conflict{
		Columns: []string{"name"},
		Update:  []string{"enabled", "last_status"},
	})
	// readme:end upsert
	if err != nil {
		t.Fatalf("upsert failed, error %v", err)
	}

	// readme:begin readback
	target := orm.OnConflict(m.Name).Replace(m.Enabled)
	saved, err := monitors.UpsertReturning(ctx,
		dashboard.Monitor{Name: "Worker", Enabled: true}, target)
	// readme:end readback
	if err != nil || !saved.Enabled || saved.ID == 0 {
		t.Fatalf("readback failed, error %v", err)
	}

	// readme:begin harddelete
	removed, err := monitors.WhereID(saved.ID).Delete(ctx)
	// readme:end harddelete
	if err != nil || removed != 1 {
		t.Fatalf("harddelete failed, error %v", err)
	}
}

// TestCookbookCatalog exercises tenant visibility, assigned keys, optimistic edits and pivot writes.
func TestCookbookCatalog(t *testing.T) {
	ctx := t.Context()
	pool, db := catalogDB(t)

	// readme:begin defaults
	accounts := catalog.Account{}.Query(db)
	a := catalog.Account{}.Columns()
	account, err := accounts.InsertReturning(ctx,
		catalog.Account{TenantID: 1, Name: "Operations"}, "version")
	// readme:end defaults
	if err != nil || account.Version != 1 {
		t.Fatalf("defaults failed, error %v", err)
	}

	// readme:begin increment
	changed, err := accounts.WhereID(account.ID).Update(ctx, orm.Changes(
		a.Name.Set("Platform"),
		a.Version.Add(1),
	))
	// readme:end increment
	if err != nil || changed != 1 {
		t.Fatalf("increment failed, error %v", err)
	}

	// readme:begin cas
	err = accounts.CompareAndSwap(ctx, account.ID, "version", 2, a.Name.Set("Infra"))
	// readme:end cas
	if err != nil {
		t.Fatalf("cas failed, error %v", err)
	}
	if err := accounts.CompareAndSwap(ctx, account.ID, "version", 2, a.Name.Set("stale")); !errors.Is(err, orm.ErrConflict) {
		t.Fatal(err)
	}

	// readme:begin averages
	type Versions struct {
		TenantID int64
		Total    int64
		Mean     float64
	}
	var versions Versions
	stats, err := orm.GroupBy(accounts, &versions).
		Sum(orm.As(a.Version, &versions.Total)).
		Avg(orm.As(a.Version, &versions.Mean)).
		All(ctx)
	// readme:end averages
	if err != nil || len(stats) != 1 || stats[0].Total != 3 || stats[0].Mean != 3 {
		t.Fatalf("averages failed, error %v", err)
	}

	// readme:begin attach
	tags := catalog.Tag{}.Query(db)
	err = tags.InsertMany(ctx, []catalog.Tag{
		{ID: "api", TenantID: 1}, {ID: "ops", TenantID: 1},
	})
	if err == nil {
		err = account.EditTags(db).Attach(ctx, "api", "ops")
	}
	// readme:end attach
	if err != nil {
		t.Fatalf("attach failed, error %v", err)
	}

	// readme:begin composite
	key := catalog.MembershipKey{AccountID: account.ID, TagID: "ops"}
	link, err := catalog.Membership{}.Query(db).ByID(ctx, key)
	// readme:end composite
	if err != nil || link.TagID != "ops" {
		t.Fatalf("composite failed, error %v", err)
	}

	// readme:begin profile
	_, err = orm.InsertRelated(ctx, accounts, account.ID,
		catalog.Account{}.WithProfile(), catalog.Profile{TenantID: 1})
	// readme:end profile
	if err != nil {
		t.Fatalf("profile failed, error %v", err)
	}

	// readme:begin inverse
	loaded, err := accounts.WithProfile(catalog.Profile{}.WithAccount()).
		WithTags().ByID(ctx, account.ID)
	// readme:end inverse
	if err != nil || loaded.Profile == nil || loaded.Profile.Account == nil || len(loaded.Tags) != 2 {
		t.Fatalf("inverse failed, error %v", err)
	}

	// readme:begin pivot
	links := account.EditTags(db)
	err = links.Replace(ctx, "ops")
	// readme:end pivot
	if err != nil {
		t.Fatalf("pivot failed, error %v", err)
	}

	// readme:begin detach
	err = links.Detach(ctx, "ops")
	// readme:end detach
	if err != nil {
		t.Fatalf("detach failed, error %v", err)
	}
	if err := links.Clear(ctx); err != nil {
		t.Fatal(err)
	}

	// readme:begin delete
	deleted, err := accounts.WhereID(account.ID).Delete(ctx)
	// readme:end delete
	if err != nil || deleted != 1 {
		t.Fatalf("delete failed, error %v", err)
	}
	if _, err := accounts.ByID(ctx, account.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}

	// readme:begin trash
	archived, err := accounts.OnlyDeleted().ByID(ctx, account.ID)
	// readme:end trash
	if err != nil || archived.Name != "Infra" {
		t.Fatalf("trash failed, error %v", err)
	}

	// readme:begin restore
	restored, err := accounts.WhereID(archived.ID).Restore(ctx)
	// readme:end restore
	if err != nil || restored != 1 {
		t.Fatalf("restore failed, error %v", err)
	}

	// readme:begin prepared
	err = db.Transaction(ctx, func(tx orm.DB) error {
		return tx.Prepared(4, func(session orm.DB) error {
			_, err := catalog.Account{}.Query(session).ByID(ctx, account.ID)
			return err
		})
	})
	// readme:end prepared
	if err != nil {
		t.Fatalf("prepared failed, error %v", err)
	}

	// readme:begin savepoint
	discard := errors.New("discard trial edit")
	err = db.Transaction(ctx, func(tx orm.DB) error {
		err := tx.Transaction(ctx, func(trial orm.DB) error {
			if err := (catalog.Account{}).Query(trial).UpdateOne(ctx, account.ID, a.Name.Set("Trial")); err != nil {
				return err
			}
			return discard
		})
		if errors.Is(err, discard) {
			return nil
		}
		return err
	})
	// readme:end savepoint
	if err != nil {
		t.Fatal(err)
	}
	if original, err := accounts.ByID(ctx, account.ID); err != nil || original.Name != "Infra" {
		t.Fatal(original, err)
	}

	// readme:begin bind
	tx, err := pool.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		_, err = catalog.Account{}.Query(db.BindTx(tx)).ByID(ctx, account.ID)
		if err == nil {
			err = tx.Commit()
		}
	}
	// readme:end bind
	if err != nil {
		t.Fatalf("bind failed, error %v", err)
	}
}

// TestCookbookLocks exercises the server-only lock modifiers against real writer transactions.
func TestCookbookLocks(t *testing.T) {
	for _, dialect := range []orm.Dialect{orm.Postgres, orm.MySQL} {
		t.Run(string(dialect), func(t *testing.T) {
			ctx := t.Context()
			db := orm.Open(poolFor(t, dialect), orm.Config{Dialect: dialect})
			row := dashboard.Monitor{Name: "Checkout", Enabled: true}
			if err := row.Query(db).Insert(ctx, &row); err != nil {
				t.Fatal(err)
			}

			// readme:begin lock
			err := db.Transaction(ctx, func(tx orm.DB) error {
				m := dashboard.Monitor{}.Columns()
				pending := dashboard.Monitor{}.Query(tx).Filter(m.Enabled.Eq(true))
				rows, err := pending.Sort(m.ID.Asc()).ForUpdate().SkipLocked().Limit(8).All(ctx)
				if err != nil {
					return err
				}
				for _, row := range rows {
					if err := pending.UpdateOne(ctx, row.ID, m.Enabled.Set(false)); err != nil {
						return err
					}
				}
				return nil
			})
			// readme:end lock
			if err != nil {
				t.Fatalf("lock failed, error %v", err)
			}
			got, err := row.Query(db).ByID(ctx, row.ID)
			if err != nil || got.Enabled {
				t.Fatal(got, err)
			}
		})
	}
}

// TestCookbookBoundary keeps application-owned SQL and append-only records explicit.
func TestCookbookBoundary(t *testing.T) {
	ctx := t.Context()
	pool := poolFor(t, orm.SQLite)
	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	if _, err := pool.Exec("CREATE TABLE events(source TEXT,message TEXT)"); err != nil {
		t.Fatal(err)
	}
	type Event struct{ Source, Message string }
	mapping := orm.Model[Event]{Name: "events", Columns: []string{"source", "message"}, InsertColumns: []string{"source", "message"},
		Bind:   func(e *Event, d []any) { d[0], d[1] = &e.Source, &e.Message },
		Values: func(e *Event, d []any) { d[0], d[1] = e.Source, e.Message },
	}
	source := orm.BindColumn[Event, string](&mapping, 0)

	// readme:begin appendonly
	events := orm.AppendOnly(db, &mapping)
	event := Event{Source: "worker", Message: "retry"}
	err := events.InsertMany(ctx, []Event{event, event})
	// readme:end appendonly
	if err != nil {
		t.Fatalf("appendonly failed, error %v", err)
	}

	// readme:begin duplicates
	counts, err := events.GroupBy(source).Count(ctx)
	// readme:end duplicates
	if err != nil || len(counts) != 1 || counts[0].Count != 2 {
		t.Fatalf("duplicates failed, error %v", err)
	}

	// readme:begin cleanup
	deleted, err := orm.Keyless(db, &mapping).Filter(source.Eq("worker")).Delete(ctx)
	// readme:end cleanup
	if err != nil || deleted != 2 {
		t.Fatalf("cleanup failed, error %v", err)
	}
	if _, err := pool.Exec("INSERT INTO monitors VALUES (1,'Checkout',true,'down',NULL),(2,'Search',true,'up',NULL); INSERT INTO checks VALUES (1,1,'down'),(2,1,'down'),(3,2,'up')"); err != nil {
		t.Fatal(err)
	}

	primary, reader := pool, poolFor(t, orm.SQLite)

	// readme:begin route
	routed := orm.Open(primary, orm.Config{
		Dialect: orm.SQLite,
		Resolve: orm.Replicas(primary, reader),
	})
	latest, err := dashboard.Monitor{}.Query(routed.Primary()).ByID(ctx, 1)
	// readme:end route
	if err != nil || latest.Name != "Checkout" {
		t.Fatalf("route failed, error %v", err)
	}

	// readme:begin window
	const query = `WITH ranked AS (
	    SELECT id, ROW_NUMBER() OVER (
	        PARTITION BY monitor_id ORDER BY id DESC
	    ) AS position
	    FROM checks WHERE status = ?
	)
	SELECT id FROM ranked WHERE position = 1 ORDER BY id`

	var latestIDs []int64
	err = db.Raw(ctx, query, func(rows *sql.Rows) error {
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			latestIDs = append(latestIDs, id)
		}
		return rows.Err()
	}, "down")
	// readme:end window
	if err != nil || !slices.Equal(latestIDs, []int64{2}) {
		t.Fatalf("window failed, error %v", err)
	}

	// readme:begin derived
	const countGroups = `SELECT COUNT(*) FROM (
	    SELECT monitor_id FROM checks
	    WHERE status = ?
	    GROUP BY monitor_id HAVING COUNT(*) >= ?
	) AS failures`
	var groupCount int64
	err = pool.QueryRowContext(ctx, countGroups, "down", 2).Scan(&groupCount)
	// readme:end derived
	if err != nil || groupCount != 1 {
		t.Fatal(groupCount, err)
	}

	// readme:begin tuples
	const countPairs = `SELECT COUNT(*) FROM (
	    SELECT DISTINCT monitor_id, status FROM checks
	    WHERE (monitor_id, status) IN ((?, ?), (?, ?))
	) AS pairs`
	var pairCount int64
	err = pool.QueryRowContext(ctx, countPairs, 1, "down", 2, "up").Scan(&pairCount)
	// readme:end tuples
	if err != nil || pairCount != 2 {
		t.Fatal(pairCount, err)
	}

	// readme:begin compound
	const repeats = `SELECT COUNT(*) FROM monitors AS m
	JOIN checks AS first ON first.monitor_id = m.id
	JOIN checks AS later ON later.monitor_id = first.monitor_id
	    AND later.status = first.status AND later.id > first.id
	WHERE m.enabled = ?`
	var repeated int64
	err = pool.QueryRowContext(ctx, repeats, true).Scan(&repeated)
	// readme:end compound
	if err != nil || repeated != 1 {
		t.Fatal(repeated, err)
	}

	// readme:begin union
	const attention = `SELECT COUNT(*) FROM (
	    SELECT id FROM monitors WHERE enabled = ?
	    UNION
	    SELECT monitor_id FROM checks WHERE status = ?
	) AS matching`
	var services int64
	err = pool.QueryRowContext(ctx, attention, false, "down").Scan(&services)
	// readme:end union
	if err != nil || services != 1 {
		t.Fatal(services, err)
	}
}
