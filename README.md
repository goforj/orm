<p align="center">
  <img src="https://raw.githubusercontent.com/goforj/orm/main/docs/assets/logo.png" width="300" alt="GoForj ORM">
</p>

<p align="center">Query Go models and load related records in batches with your existing database/sql pool.</p>

<p align="center">
  <a href="https://pkg.go.dev/goforj.dev/orm"><img src="https://pkg.go.dev/badge/goforj.dev/orm.svg" alt="Go Reference"></a>
  <a href="https://github.com/goforj/orm/releases/tag/v0.1.0"><img src="https://img.shields.io/badge/version-v0.1.0-blue" alt="Version v0.1.0"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License MIT"></a>
  <a href="https://github.com/goforj/orm/actions/workflows/ci.yml"><img src="https://github.com/goforj/orm/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/goforj/orm/actions/workflows/security.yml"><img src="https://github.com/goforj/orm/actions/workflows/security.yml/badge.svg" alt="Security"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/core-1.25%2B-blue?logo=go" alt="Core requires Go 1.25 or newer"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#generate-a-model-package">Models</a> ·
  <a href="#api">Query index</a> ·
  <a href="#query-cookbook">Cookbook</a> ·
  <a href="#examples">Examples</a> ·
  <a href="#development">Development</a>
</p>

## Quick start

Load enabled monitors and their check histories. Run the [SQLite example](integration/examples/quickstart/main.go) from the repository root with Go 1.26 or newer. No database server is required.

```sh
go -C integration run ./examples/quickstart
# Checkout up
```

The example uses [GoForj SQLite](https://github.com/goforj/sqlite) to create an in-memory database. It inserts a monitor and records a check. With an open SQLite pool, the read uses `goforj.dev/orm` and the [dashboard models](dashboard).

```go
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
monitors, err := dashboard.Monitor{}.Query(db).
	Where("enabled = ?", true).
	OrderByDesc("id").
	Limit(50).
	WithChecks().
	All(ctx)
if err != nil {
	return err
}

for _, monitor := range monitors {
	for _, check := range monitor.Checks {
		fmt.Println(monitor.Name, check.Status)
		// Checkout up
	}
}
```

This page takes two queries, one for the monitor and one for its checks. Iterating over `monitor.Checks` issues no further queries.

## Generate a model package

The install commands below select the published v0.1.0 release. The [query cookbook](#query-cookbook) tracks this checkout, including typed columns, grouped reports, and selected updates added after v0.1.0. Run those examples from the repository with its matching generator.

The core supports Go 1.25 with your own driver. Build the generator with Go 1.26 or newer. From your application's Go module, install matching versions of the runtime and generator.

```sh
go get goforj.dev/orm@v0.1.0
go install goforj.dev/orm/cmd/ormgen@v0.1.0
```

For a local checkout, follow the [build instructions](GUIDE.md#generate-a-model-package). If you already use the GitHub import path, follow the [migration guide](GUIDE.md#existing-applications).

With `ormgen` on your path and an existing SQLite database, scaffold one file per model. Skip the two `make:model` commands if your models already define `TableName`.

```sh
export ORM_DATABASE=/path/to/app.sqlite
ormgen make:model -dir internal/uptime -table monitors
ormgen make:model -dir internal/uptime -table checks
ormgen sync -dir internal/uptime -diff
ormgen sync -dir internal/uptime
```

Edit `monitor.go` and `check.go` to declare relationships and add application methods. Sync infers supported foreign keys and maintains the marked relationship fields. It replaces one [queries_gen.go](dashboard/queries_gen.go) per package and removes it when the last model goes away. Use `sync -check` in CI to catch stale files.

## API

| Task | Start here |
| --- | --- |
| Find records | [Lookups](#find-one-or-many), [filters](#combine-predicates), [pagination and streaming](#page-and-stream) |
| Follow relationships | [Nested loads and child filters](#load-relationships), [joins and subqueries](#subqueries-and-joins) |
| Build reports | [Projections and distinct values](#select-fields-and-values), [grouping and aggregates](#aggregate-and-rank) |
| Write rows | [Inserts](#insert-rows-and-children), [selected updates](#update-selected-fields), [conflict handling](#handle-conflicts) |
| Coordinate changes | [Defaults and revisions](#defaults-and-concurrent-edits), [relationship edits](#edit-relationships-and-composite-keys), [deletion](#delete-and-restore) |
| Control execution | [Transactions and locks](#transactions-and-locks), [tables without keys](#tables-without-keys), [routing](#route-a-read) |
| Go beyond the builder | [Windows](#use-explicit-sql), [derived tables and unions](#queries-that-need-sql), [GORM query comparison](docs/gorm-queries.md), [performance](#measure-query-cost) |

## Examples

### Insert a monitor

The application opens and closes the pool. Choose the dialect that matches its driver. After a successful insert, `monitor.ID` holds the generated key.

```go
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
monitor := dashboard.Monitor{Name: "Checkout", Enabled: true}
if err := monitor.Query(db).Insert(ctx, &monitor); err != nil {
	return err
}
```

### Record a check

Pass the transaction to both queries. If the status update fails, the check rolls back with it.

```go
func RecordCheck(ctx context.Context, db orm.DB, monitorID int64, status string) error {
	return db.Transaction(ctx, func(tx orm.DB) error {
		check := Check{MonitorID: monitorID, Status: status}
		if err := check.Query(tx).Insert(ctx, &check); err != nil {
			return err
		}
		return Monitor{}.Query(tx).UpdateOne(ctx, monitorID, MonitorStatusUpdate{LastStatus: status})
	})
}
```

### Declare relationships

The dashboard schema has no foreign key on `checks.monitor_id`. The model declares the link with a Go field. Notes use both an owner ID and an owner kind.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

Use `WithChecks()` on a query to fetch checks. Pass `dashboard.Check{}.WithNotes()` to `WithChecks` to [load the next level](GUIDE.md#read-a-graph).

## Query cookbook

Add `//orm:columns` above each model that needs typed selectors, as in [monitor.go](dashboard/monitor.go). Run `ormgen sync -native` with the matching generator. The selectors share the model mapping. Selecting a column from the wrong model [fails to compile](testdata/nativeapp/invalid.go.txt).

The examples share query variables within each section. Each snippet shows the operation and its result variables. Check `err` before using a result or continuing to the next operation. The linked tests include the setup, error checks, and expected rows.

### Start with the model

Run the [cookbook tests](integration/cookbook_test.go) from this checkout with `go -C integration test -run Cookbook -count=1 .`. The tests use in-memory SQLite. The lock example runs only with a disposable server. Run `./scripts/test-postgres ./integration -run TestCookbookLocks` or `./scripts/test-mysql ./integration -run TestCookbookLocks` with Docker.

Start with `ctx`, an open `db`, and two [dashboard models](dashboard). The fixture has two enabled monitors and one disabled monitor. Checkout has three checks, Search has one, and Worker has none.

```go
monitors := dashboard.Monitor{}.Query(db)
checks := dashboard.Check{}.Query(db)
m := dashboard.Monitor{}.Columns()
c := dashboard.Check{}.Columns()
active := monitors.Filter(m.Enabled.Eq(true))
failed := checks.Filter(c.Status.Eq("down"))
```

Each query is reusable. Adding a filter to `active` leaves `monitors` unchanged. Pass a query through a Go function to reuse a scope.

```go
outages := func(q dashboard.MonitorQuery) dashboard.MonitorQuery {
	return q.Filter(m.LastStatus.Eq("down"))
}
offline, err := outages(active).All(ctx)
```

### Find one or many

Look up a primary key within a filter. A missing or hidden row returns `sql.ErrNoRows`.

```go
checkout, err := active.ByID(ctx, 1)
```

Choose the first or last row with an explicit order. Without an order, the database can return any match.

```go
latest, err := failed.Sort(c.ID.Desc()).First(ctx)
```

Fetch a set of keys in a predictable order. An empty ID slice matches nothing.

```go
ids := []int64{1, 2}
rows, err := monitors.WhereIDs(ids).Sort(m.Name.Asc()).All(ctx)
```

Check whether any row matches without loading the model.

```go
found, err := failed.Filter(c.MonitorID.Eq(checkout.ID)).Exists(ctx)
```

Count all matching rows before adding an order, limit, offset, or preload.

```go
total, err := failed.Count(ctx)
```

### Combine predicates

Pass conditions together for AND. Use separate branches for OR. This keeps the enabled check outside both alternatives.

```go
matches, err := active.
	WhereAny(
		monitors.Filter(m.ID.Between(1, 2), orm.Like(m.Name, "Che%")),
		monitors.Filter(m.OwnerID.IsNull()),
	).
	WhereNot(monitors.Filter(m.LastStatus.In("idle", "paused"))).
	All(ctx)
```

Compare two columns, normalize a name, and set the placement of nulls.

```go
named, err := monitors.
	Filter(orm.Compare(m.ID, orm.LT, m.OwnerID),
		orm.Lower(orm.Trim(m.Name)).Eq("checkout")).
	Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc()).
	All(ctx)
```

Use `Eq`, `Ne`, `Gt`, `Gte`, `Lt`, `Lte`, `Between`, `In`, `NotIn`, `IsNull`, and `IsNotNull` on mapped columns. An empty `NotIn` adds no restriction. It cannot authorize a write on its own.

Order by the owner ID when present and fall back to the monitor ID when it is NULL.

```go
effective := orm.Coalesce(m.OwnerID, m.ID)
sorted, err := active.Sort(effective.Asc(), m.ID.Asc()).All(ctx)
```

Inspect a parameterized statement before execution. The second result counts arguments and keeps values private.

```go
statement, arguments, err := active.Filter(m.ID.NotIn(2, 3)).Inspect(ctx)
```

### Page and stream

Return one page and the matching total. The count and page are separate reads. Use a transaction with the isolation your snapshot needs.

```go
page, count, err := active.Sort(m.ID.Asc()).Offset(1).Limit(1).AllWithCount(ctx)
```

For a continuation, keep the same filters and order. Pass the last row back only when another page exists.

```go
ordered := active.Sort(m.ID.Asc()).Limit(1)
part, more, err := ordered.PageAfter(ctx, nil)
if err == nil && more {
	part, more, err = ordered.PageAfter(ctx, &part[len(part)-1])
}
```

Use `AllAfter(ctx, last)` when you only need the next rows. Cursors use mapped ordering columns. See [compound and nullable cursors](integration/cursor_test.go).

Stream one model at a time. Return an error from the callback to stop. This example appends to a `[]string` named `names`.

```go
err = active.Sort(m.ID.Asc()).Each(ctx, func(row dashboard.Monitor) error {
	names = append(names, row.Name)
	return nil
})
```

Process bounded batches after the page cursor closes. This is useful when each batch needs more queries.

```go
processed := 0
err = monitors.Batches(ctx, 2, func(batch []dashboard.Monitor) error {
	processed += len(batch)
	return nil
})
```

### Load relationships

Load sibling paths and a nested path. Notes on a monitor and notes on a check share a table and use different owner kinds.

```go
graph, err := monitors.
	WithNotes().
	WithChecks(dashboard.Check{}.WithNotes()).
	ByID(ctx, checkout.ID)
```

Load the newest matching child **per parent**. The order and limit belong to the relationship. A parent with no match stays in the result.

```go
down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
withLatest, err := active.With(down.Sort(c.ID.Desc()).Limit(1)).
	Sort(m.ID.Asc()).All(ctx)
```

Filter parents by the number of matching children. Load the same path explicitly when the response also needs those children.

```go
unhealthy, err := active.WhereHasAtLeast(down, 2).With(down).All(ctx)
```

Find monitors without any checks. A filtered path would test only the matching children.

```go
untested, err := monitors.WhereMissing(dashboard.Monitor{}.WithChecks()).All(ctx)
```

Require a matching grandchild without loading the graph.

```go
annotated := down.WhereHas(dashboard.Check{}.WithNotes())
flagged, err := monitors.WhereHas(annotated).All(ctx)
```

### Subqueries and joins

Use a single-column membership subquery when both sides share the same session. The inner and outer columns must have compatible Go types.

```go
affected, err := active.Filter(orm.InQuery(m.ID, failed, c.MonitorID)).All(ctx)
```

Return a pair for each matching check. An inner join can repeat a monitor. Use a relationship load if you want a slice on each monitor.

```go
type Service struct{ Name string }
type Failure struct{ Status string }
pairs, err := orm.JoinAs[Service, Failure](ctx, active, "id", failed, "monitor_id")
```

Use `orm.Join(ctx, active, "id", failed, "monitor_id")` for complete models. The inner join API still takes mapped key names.

Keep unmatched parents with a left join. A nil child ID distinguishes an absent row from a nullable value on an existing row.

```go
type OptionalCheck struct {
	ID     *int64
	Status *string
}
allPairs, err := orm.LeftJoinAs[Service, OptionalCheck](ctx, active, m.ID, failed, c.MonitorID)
```

### Select fields and values

Return a smaller Go type. Only mapped result fields are selected.

```go
type Card struct {
	ID   int64
	Name string
}
cards, err := orm.ProjectWith[Card](ctx, active.Sort(m.ID.Asc()))
```

Rename a result, transform a column, and supply a fallback for SQL NULL. Use addresses from one result variable.

```go
type Label struct {
	Title string
	Owner int64
}
var label Label
labels, err := orm.ProjectWith[Label](ctx, active.Sort(m.ID.Asc()),
	orm.SelectAs(orm.Upper(m.Name), &label, &label.Title),
	orm.OrDefault(m.OwnerID, int64(0), &label, &label.Owner))
```

Read a single value from one matching row.

```go
name, err := orm.Value[string](ctx, monitors.WhereID(1), "name")
```

Read one column from many rows. Use `DistinctValues` to remove duplicates.

```go
statuses, err := orm.Pluck[string](ctx, checks.Sort(c.ID.Asc()), "status")
```

Get the distinct statuses for this set of checks.

```go
unique, err := orm.DistinctValues[string](ctx, checks, "status")
```

### Aggregate and rank

Read a nullable aggregate. A nil result means no non-null values contributed.

```go
lastID, err := orm.Aggregate[int64](ctx, failed, "MAX", "id")
```

Count distinct owners without transferring their IDs. With no grouping fields, the projection returns one aggregate row. SQL excludes NULL owners from this count.

```go
type Distinct struct{ Owners int64 }
var result Distinct
distinct, err := orm.GroupBy(active, &result).CountDistinct(m.OwnerID, &result.Owners).All(ctx)
```

Add counts to a root page without loading children. Search stays in the result with zero failures.

```go
type Health struct {
	Name        string
	Failures    int64
	HasFailures bool
}
health, err := orm.ProjectWith[Health](ctx, active.Sort(m.ID.Asc()),
	down.Count("Failures"), down.Exists("HasFailures"))
```

Rank all matching groups before limiting the result. This returns one row per monitor with at least two failures.

```go
ranked, err := failed.GroupBy(c.MonitorID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	Count(ctx)
```

Read `row.Key.MonitorID` and `row.Count`. Ties sort by the grouping keys. Each key occupies the size of the model in Go, with unselected fields set to zero. A narrow projection can save memory for wide models.

Group by several columns. Here the database returns three combinations across the two monitored services.

```go
totals, err := checks.GroupBy(c.MonitorID, c.Status).Count(ctx)
```

Use a report for several measures or a different sort. Unassigned exported fields form the group key.

```go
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
```

Use the same result variable throughout. The [aggregate tests](integration/group_test.go) also exercise sums, averages, nullable results, empty inputs, and grouped pagination.

Get a map keyed by the parent ID. Parents without matching children have no entry.

```go
lastFailures, err := orm.RelatedAggregate[int64, int64](ctx,
	active, "id", failed, "monitor_id", "MAX", "id")
```

### Insert rows and children

The write examples start with empty tables and the same query bindings. The monitor name has a unique index. The [single insert](#insert-a-monitor) writes its generated key back to the model.

Keep generated IDs when later writes need them. Here `owner` is an `int64`.

```go
batch := []dashboard.Monitor{
	{Name: "Checkout", Enabled: true, OwnerID: &owner},
	{Name: "Search", Enabled: true, OwnerID: &owner},
}
err := monitors.InsertMany(ctx, batch)
```

Insert a check through a visible owner. The relationship supplies the foreign key.

```go
check, err := orm.InsertRelated(ctx, monitors, batch[0].ID,
	dashboard.Monitor{}.WithChecks(), dashboard.Check{Status: "down"})
```

Skip ID readback for an import that only needs success or failure.

```go
err = checks.InsertManyWithoutIDs(ctx, []dashboard.Check{
	{MonitorID: batch[0].ID, Status: "up"},
	{MonitorID: batch[1].ID, Status: "up"},
})
```

The ORM splits large writes at driver parameter limits. Generated key readback and hooks can require extra statements. See [batch behavior](integration/conflict_batch_test.go).

### Update selected fields

Disable two monitors and clear their owners in one statement. An omitted selected field writes its Go zero value. Leave a field out of `Select` to keep its stored value.

```go
ids := []int64{batch[0].ID, batch[1].ID}
changed, err := monitors.WhereIDs(ids).
	Select(m.Enabled, m.OwnerID).
	Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil})
```

Update one field on a known key. `UpdateOne` returns `sql.ErrNoRows` when the row is missing or hidden.

```go
err = monitors.UpdateOne(ctx, ids[0], m.LastStatus.Set("down"))
```

Apply different changes to different keys in one transaction. A failure rolls back the batch.

```go
edited, err := monitors.UpdateEach(ctx,
	monitors.Edit(ids[0], m.Enabled.Set(true)),
	monitors.Edit(ids[1], m.LastStatus.Set("up")),
)
```

Use a complete record for lifecycle callbacks. `Save` inserts when a generated ID is unset. An existing key must match a visible row.

```go
current, err := monitors.ByID(ctx, ids[0])
if err == nil {
	current.LastStatus = "up"
	err = monitors.Save(ctx, &current)
}
```

Filtered updates require a predicate. They return the driver's affected count. MySQL can report zero when a write leaves the value unchanged.

### Handle conflicts

Find a monitor by a unique name. Defaults apply only when creating the row.

```go
service, err := monitors.FindOrCreate(ctx,
	dashboard.Monitor{Name: "Checkout", Enabled: false}, "name")
```

Ignore a duplicate on the named key and insert the missing monitor.

```go
incoming := []dashboard.Monitor{{Name: "Checkout"}, {Name: "Worker"}}
err = monitors.InsertOrIgnore(ctx, incoming, "name")
```

Replace only the named fields on a conflict. For a compound unique index, include every key column in index order.

```go
err = monitors.Upsert(ctx, incoming, orm.Conflict{
	Columns: []string{"name"},
	Update:  []string{"enabled", "last_status"},
})
```

Read the stored row on the same writer before commit. The typed conflict target binds both the key and the replacement fields.

```go
target := orm.OnConflict(m.Name).Replace(m.Enabled)
saved, err := monitors.UpsertReturning(ctx,
	dashboard.Monitor{Name: "Worker", Enabled: true}, target)
```

Bulk upserts skip per-record create hooks. See [competing indexes and concurrent writers](integration/contention_test.go) before relying on a particular statement count.

On a model without a soft-delete column, a filtered delete removes matching rows. Use `DeleteRecord` when per-record callbacks must run.

```go
removed, err := monitors.WhereID(saved.ID).Delete(ctx)
```

### Defaults and concurrent edits

These examples use the [catalog schema](integration/catalog/schema.sql). The session applies [tenant policy](integration/catalog_test.go) for tenant 1. The database supplies a default version of 1.

Ask the database to supply a default and return the stored value. Use `InsertWithDefaults` when you only need the generated identity.

```go
accounts := catalog.Account{}.Query(db)
a := catalog.Account{}.Columns()
account, err := accounts.InsertReturning(ctx,
	catalog.Account{TenantID: 1, Name: "Operations"}, "version")
```

Increment a counter in the same statement as a replacement. This avoids a read followed by a stale write.

```go
changed, err := accounts.WhereID(account.ID).Update(ctx, orm.Changes(
	a.Name.Set("Platform"),
	a.Version.Add(1),
))
```

Require a known revision. A stale revision returns `orm.ErrConflict`. A successful edit increments the revision.

```go
err = accounts.CompareAndSwap(ctx, account.ID, "version", 2, a.Name.Set("Infra"))
```

For a numeric measure, sum and average the account versions by tenant. The [catalog](integration/catalog) session exposes only the authorized tenant.

```go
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
```

### Edit relationships and composite keys

Insert two tags with assigned string keys and attach both to the account.

```go
tags := catalog.Tag{}.Query(db)
err = tags.InsertMany(ctx, []catalog.Tag{
	{ID: "api", TenantID: 1}, {ID: "ops", TenantID: 1},
})
if err == nil {
	err = account.EditTags(db).Attach(ctx, "api", "ops")
}
```

Use the generated key to look up a single join row. `WhereIDs` also accepts a slice of these keys and preserves the pairs.

```go
key := catalog.MembershipKey{AccountID: account.ID, TagID: "ops"}
link, err := catalog.Membership{}.Query(db).ByID(ctx, key)
```

Create a one-to-one child and load the inverse relationship alongside the tag collection.

```go
_, err = orm.InsertRelated(ctx, accounts, account.ID,
	catalog.Account{}.WithProfile(), catalog.Profile{TenantID: 1})
```

The profile is a pointer. The many-to-many tags are a slice.

```go
loaded, err := accounts.WithProfile(catalog.Profile{}.WithAccount()).
	WithTags().ByID(ctx, account.ID)
```

Replace the visible links. Detaching a tag leaves the tag itself in place.

```go
links := account.EditTags(db)
err = links.Replace(ctx, "ops")
```

Remove one link or use `links.Clear(ctx)` to remove all visible links.

```go
err = links.Detach(ctx, "ops")
```

### Delete and restore

On a soft-deletable model, ordinary reads exclude deleted rows. Tenant restrictions still apply.

```go
deleted, err := accounts.WhereID(account.ID).Delete(ctx)
```

Read the deleted record through the same tenant scope.

```go
archived, err := accounts.OnlyDeleted().ByID(ctx, account.ID)
```

Restore the row by key.

```go
restored, err := accounts.WhereID(archived.ID).Restore(ctx)
```

### Transactions and locks

Keep prepared statements inside a transaction. A nested transaction uses a savepoint. Return an error to roll back its work.

```go
err = db.Transaction(ctx, func(tx orm.DB) error {
	return tx.Prepared(4, func(session orm.DB) error {
		_, err := catalog.Account{}.Query(session).ByID(ctx, account.ID)
		return err
	})
})
```

Roll back a trial edit while letting the outer transaction continue. Propagate unexpected errors to roll back the outer transaction too.

```go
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
```

Share a caller-owned transaction with `database/sql` or [sqlc](integration/sqlc_test.go). The caller controls commit and rollback.

```go
tx, err := pool.BeginTx(ctx, nil)
if err == nil {
	defer tx.Rollback()
	_, err = catalog.Account{}.Query(db.BindTx(tx)).ByID(ctx, account.ID)
	if err == nil {
		err = tx.Commit()
	}
}
```

On PostgreSQL or MySQL, acquire row locks in a writer transaction. Process the rows before the callback returns. SQLite rejects this query.

```go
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
```

Use `NoWait()` in place of `SkipLocked()` to fail on contention. See [competing writers](integration/contention_test.go) and [transaction isolation](SESSIONS.md).

### Tables without keys

A generated append-only model exposes reads and inserts without inventing an ID. This example uses the same [mapping](integration/cookbook_test.go) directly. Both identical events survive.

Append duplicate events without assigning a primary key.

```go
events := orm.AppendOnly(db, &mapping)
event := Event{Source: "worker", Message: "retry"}
err := events.InsertMany(ctx, []Event{event, event})
```

Count duplicates by their mapped source column.

```go
counts, err := events.GroupBy(source).Count(ctx)
```

Opt into filtered cleanup with `//orm:keyless` on a generated model. The equivalent explicit binding below deletes **both** matches.

```go
deleted, err := orm.Keyless(db, &mapping).Filter(source.Eq("worker")).Delete(ctx)
```

### Route a read

Configure your resolver or tenant policy before choosing a shard. A shard key alone does not add a tenant predicate. See the [tenant policy](integration/catalog_test.go) and [table routing tests](integration/db_test.go).

With two open pools, send a read to the primary when it must observe the last write.

```go
routed := orm.Open(primary, orm.Config{
	Dialect: orm.SQLite,
	Resolve: orm.Replicas(primary, reader),
})
latest, err := dashboard.Monitor{}.Query(routed.Primary()).ByID(ctx, 1)
```

### Use explicit SQL

Use SQL for a derived table, a window, a union, an arbitrary join predicate, or a multi-column DISTINCT. Keep values in parameters. This SQLite example uses a common table expression and a window to select the last failure per monitor.

Use `Raw` only on an unscoped writer. It rejects policies, table routing, resolvers, and shard sessions. For scoped SQL, own the tenant predicates and connection choice explicitly.

```go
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
```

### Queries that need SQL

These SQLite examples use the application's `*sql.DB` directly. They bypass ORM policies, hooks, and routing. For a shared transaction, run the statements on the same `*sql.Tx` you pass to `BindTx`. Adapt placeholders to your driver.

Count qualifying groups in the database when you only need a scalar count.

```go
const countGroups = `SELECT COUNT(*) FROM (
    SELECT monitor_id FROM checks
    WHERE status = ?
    GROUP BY monitor_id HAVING COUNT(*) >= ?
) AS failures`
var groupCount int64
err = pool.QueryRowContext(ctx, countGroups, "down", 2).Scan(&groupCount)
```

Match complete tuples and count distinct monitor and status pairs.

```go
const countPairs = `SELECT COUNT(*) FROM (
    SELECT DISTINCT monitor_id, status FROM checks
    WHERE (monitor_id, status) IN ((?, ?), (?, ?))
) AS pairs`
var pairCount int64
err = pool.QueryRowContext(ctx, countPairs, 1, "down", 2, "up").Scan(&pairCount)
```

Join the same table twice to count ordered pairs of checks with the same status. The second join needs several predicates.

```go
const repeats = `SELECT COUNT(*) FROM monitors AS m
JOIN checks AS first ON first.monitor_id = m.id
JOIN checks AS later ON later.monitor_id = first.monitor_id
    AND later.status = first.status AND later.id > first.id
WHERE m.enabled = ?`
var repeated int64
err = pool.QueryRowContext(ctx, repeats, true).Scan(&repeated)
```

Combine disabled monitors with monitors that have failed. UNION removes duplicates.

```go
const attention = `SELECT COUNT(*) FROM (
    SELECT id FROM monitors WHERE enabled = ?
    UNION
    SELECT monitor_id FROM checks WHERE status = ?
) AS matching`
var services int64
err = pool.QueryRowContext(ctx, attention, false, "down").Scan(&services)
```

## Measure query cost

Use `Inspect` to check the root statement. Count relationship queries separately. For a nonempty page, `WithChecks()` batches the child lookup across parents. Large key sets can require several batches. Use `WhereHas` for a parent filter, a count projection for a number, and `With` for the child records themselves.

Run the [side-by-side checks](benchmarks/shapes_test.go) and [report benchmarks](benchmarks/report_test.go) on SQLite. The first command compares returned values. The second records elapsed time, bytes, and allocations for a 32-group report and a 32-row update.

```sh
go -C benchmarks test -run 'TestQueryShapes|TestQuerySemantics|TestWindowReport' -count=1 .
go -C benchmarks test -run '^$' -bench '^Benchmark(GroupedReport|SelectedUpdate)$' -benchmem -count=6 .
```

The report benchmark compares raw SQL, GORM, a narrow GoForj projection, and a GoForj model key. The update benchmark compares GoForj and GORM. Use [the benchmark guide](benchmarks/README.md) to separate client overhead from server execution. Fewer allocations can still come with similar or higher execution time.

## Guides

- [Model generation, keys and schema changes](GUIDE.md#generate-a-model-package)
- [Nested loads, joins, aggregates and pagination](GUIDE.md#read-a-graph)
- [Writes, updates and bulk inserts](GUIDE.md#write-records)
- [Transactions, hooks, tenant policies and routing](SESSIONS.md)
- [GORM compatibility](gorm/README.md) and [sharing a transaction during migration](SESSIONS.md#migrate-one-gorm-operation)

## Development

```sh
make example
make vet test-race
make check-generated
make bench
```

The [module guide](MODULES.md) covers optional dependencies and database tests. The root runtime uses only the Go standard library. The SQLite example lives in the integration module to keep its driver out of your application.

`make bench` prints a local browser report. See the [benchmark guide](benchmarks/README.md) to compare revisions and the [database results](RESULTS.md) for measurements that include server execution.
