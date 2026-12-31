<p align="center">
  <img src="https://raw.githubusercontent.com/goforj/orm/main/docs/assets/logo.png" width="300" alt="GoForj ORM">
</p>

<p align="center">
  Write type-safe queries in Go or SQL. Keep your <code>*sql.DB</code>.
</p>

<p align="center">
  <a href="https://pkg.go.dev/goforj.dev/orm"><img src="https://pkg.go.dev/badge/goforj.dev/orm.svg" alt="Go Reference"></a>
  <a href="https://github.com/goforj/orm/releases/tag/v0.14.0"><img src="https://img.shields.io/badge/version-v0.14.0-blue" alt="Version v0.14.0"></a>
</p>

<p align="center">
  <a href="#run-the-example">Run it</a> ·
  <a href="#write-queries-in-sql">SQL</a> ·
  <a href="#examples">Examples</a> ·
  <a href="#installation">Install</a> ·
  <a href="#guides">Guides</a> ·
  <a href="#performance">Benchmarks</a>
</p>

<a name="start-with-the-model"></a>

## Quick Start

Use your [database session](#installation) to fetch up to 50 enabled monitors and all their checks.

```go
m := dashboard.Monitors()

active := db.Query[dashboard.Monitor]().
	Filter(m.Enabled.Eq(true)).
	Sort(m.ID.Desc()).
	Limit(50)

monitors, err := active.WithChecks().All(ctx)
```

The first query selects the monitors, highest ID first. `WithChecks()` fetches their checks in a second query. A monitor with 100 checks still takes one slot on the page.

You write the [Monitor struct](dashboard/monitor.go). `ormgen` generates `Monitors()` and `WithChecks()`. Call `Monitors()` where you need the columns. It returns a copy of the package’s column bindings without allocating or opening a connection. Go checks each filter at compile time, so `m.Enabled.Eq("yes")` fails to build.

<details>
<summary>See the Monitor model and its relationships</summary>

In [monitor.go](dashboard/monitor.go), you define the columns, table name, and relationships. `ormgen` adds the fields between the markers.

```go
//orm:columns
type Monitor struct {
	ID         int64
	Name       string
	Enabled    bool
	LastStatus string
	OwnerID    *int64
	//orm:begin relationships
	Checks []Check
	Notes  []Note
	//orm:end relationships
}

func (Monitor) TableName() string { return "monitors" }

func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

Checks belong to a monitor by ID. Notes also store the owner's type, so a monitor and a check can share an ID without sharing notes. See [how to declare relationships](docs/models.md#declare-relationships).

</details>

### Run the Example

Run the [complete example](integration/examples/quickstart/main.go) from the repository root with Go 1.27 or newer. It uses SQLite in memory.

```bash
go -C integration run ./examples/quickstart
# Checkout is up
# Monitor note: Production
# Check note: HTTP 200
```

<a name="summarize-the-same-page"></a>

### Count Checks Instead

If you only need totals, reuse `active` with a plain Go struct. `Summary` needs no tags or generated code.

```go
type Summary struct {
	Name   string
	Checks int64
}

checks := dashboard.Monitor{}.WithChecks()
summaries, err := active.Report[Summary]().
	WithCount(checks).
	All(ctx)
```

One query returns a `[]Summary` with a row for each monitor, including those with zero checks. Checkout's row is `Summary{Name: "Checkout", Checks: 1}`.

## Write Queries in SQL

[Run the checked-in example](docs/sql.md#generate-the-sql-methods) with Go 1.27. To generate `Tagged` yourself, build `ormgen` from this checkout.

Start both queries from `accounts`. Use `Filter` to list every account in tenant 7. Use `Tagged`, generated from [accounts.sql](integration/examples/models/accounts.sql), to find the ones with a gold tag. Both return `[]models.Account`.

```go
accounts := db.Query[models.Account]()
a := models.Accounts()

all, err := accounts.
	Filter(a.TenantID.Eq(7)).
	All(ctx)
if err != nil {
	return err
}
fmt.Println(len(all), "accounts")
// 3 accounts

gold, err := accounts.
	Tagged(7, "gold").
	All(ctx)
if err != nil {
	return err
}
for _, account := range gold {
	fmt.Println(account.Name)
}
// Acme
// Elm
```

**Which call should I use?** The [released generator and managed GoForj build](docs/sql.md#generate-on-save-with-goforj) use `accounts.Tagged(ctx, 7, "gold")`. After regenerating with this checkout, use `accounts.Tagged(7, "gold").All(ctx)`. Only model reads starting with `SELECT` move `ctx` to the end. [Statements starting with `WITH`, writes and standalone reports](docs/sql.md#when-does-the-query-run) still take `ctx` first.

<details>
<summary>See the SQL behind Tagged</summary>

Save `accounts.sql` beside [account.go](integration/examples/models/account.go). The filename matches the table. The sqlc comment names the method and declares that it can return multiple rows.

```sql
-- name: Tagged :many
SELECT a.*
FROM accounts AS a
JOIN memberships AS m ON m.account_id = a.id
JOIN tags AS t ON t.id = m.tag_id
              AND t.tenant_id = a.tenant_id
WHERE a.tenant_id = ?
  AND t.label = ?
  AND a.deleted_at IS NULL
ORDER BY a.id;
```

</details>

For one match, call `accounts.Tagged(7, "gold").First(ctx)`. It scans one row without adding `LIMIT 1` to your SQL.

Start from a fresh query. Put tenant and soft-delete filters, ordering, and limits in the SQL file. Chaining `Filter` before `Tagged` returns an error when the query runs. Sessions with policies, table routing, resolvers, or shards return `orm.ErrScope` for named SQL.

[See when SQL runs](docs/sql.md#when-does-the-query-run), [select a few columns](docs/sql.md#return-a-custom-result), or [write a report without a model](docs/sql.md#write-a-report-without-a-model).

## Examples

[Find](#find-and-filter) · [Pages](#page-through-results) · [Relationships](#load-related-checks) · [Writes](#create-a-monitor)

The [read examples](integration/cookbook_test.go) use three monitors. Checks are listed oldest first.

| ID | Name | Enabled | Checks |
| --- | --- | --- | --- |
| 1 | Checkout | Yes | up, down, down |
| 2 | Search | Yes | up |
| 3 | Worker | No | None |

Run the cookbook tests from the repository root. They include the SQLite setup, error handling, and expected results.

```bash
go -C integration test -run Cookbook .
```

### Find and Filter

Start with two reusable filters. `active` selects enabled monitors and `failed` selects failed checks.

```go
m := dashboard.Monitors()
c := dashboard.Checks()

monitors := db.Query[dashboard.Monitor]()
checks := db.Query[dashboard.Check]()
active := monitors.Filter(m.Enabled.Eq(true))
failed := checks.Filter(c.Status.Eq("down"))
```

Look up Checkout by ID. The same lookup with ID 3 returns `sql.ErrNoRows` because Worker is disabled.

```go
checkout, err := active.ByID(ctx, 1)
```

After checking `err`, use the monitor ID to see whether Checkout has ever failed.

```go
found, err := failed.
	Filter(c.MonitorID.Eq(checkout.ID)).
	Exists(ctx)
```

`found` is `true`. The database checks for a match without sending the check history back to Go.

<details>
<summary>Combine AND, OR, and NULL conditions</summary>

Match either a name starting with `Che` in the ID range 1 to 2, or a missing owner. Exclude idle and paused monitors in both cases.

```go
checkoutName := m.ID.Between(1, 2).
	And(m.Name.Like("Che%"))
matches, err := active.
	Filter(
		checkoutName.Or(m.OwnerID.IsNull()),
		m.LastStatus.NotIn("idle", "paused"),
	).
	All(ctx)
```

Checkout matches by ID and name. Search matches because it has no owner.

</details>

<details>
<summary>Read one field, distinct values, or a count</summary>

Read Checkout's name as a `string`.

```go
name, err := m.Name.
	From(monitors.WhereID(1)).
	First(ctx)
```

Get the distinct statuses, `"up"` and `"down"`, as a `[]string`.

```go
unique, err := c.Status.From(checks).
	Distinct(ctx)
```

Count the two failures without loading either check.

```go
total, err := failed.Count(ctx)
```

</details>

### Page through Results

Fetch the second enabled monitor and the total number of matches.

```go
page, count, err := active.
	Sort(m.ID.Asc()).
	Offset(1).
	Limit(1).
	AllWithCount(ctx)
```

The page contains Search. A separate count query returns 2 because Checkout and Search both match the filter.

<details>
<summary>Continue from a cursor</summary>

Keep the filters and sort order. When `more` is true, pass the last row back to get the next page.

```go
owners := m.OwnerID.Asc().NullsLast()
q := active.
	Sort(owners, m.ID.Desc()).
	Limit(1)
part, more, err := q.PageAfter(ctx, nil)
if err == nil && more {
	last := &part[len(part)-1]
	part, more, err = q.PageAfter(ctx, last)
}
```

For longer jobs, [stream rows or process batches](docs/queries.md#page-and-stream).

</details>

### Load Related Checks

Load the latest failure **per monitor**. Apply `Limit(1)` to the checks so you still get every enabled monitor.

```go
down := dashboard.Monitor{}.WithChecks().
	Filter(c.Status.Eq("down"))
withLatest, err := active.
	With(down.Sort(c.ID.Desc()).Limit(1)).
	Sort(m.ID.Asc()).
	All(ctx)
```

Checkout gets one failed check. Search stays in the result with an empty `Checks` slice.

To find monitors with at least two failures, filter with `WhereHasAtLeast` and load all matching checks.

```go
unhealthy, err := active.
	WhereHasAtLeast(down, 2).
	With(down).
	All(ctx)
```

Only Checkout matches. Its `Checks` slice contains both failures.

<details>
<summary>Missing checks and nested notes</summary>

Find Worker by looking for an empty check history. Start with `monitors` to include disabled rows.

```go
history := dashboard.Monitor{}.WithChecks()
untested, err := monitors.
	WhereMissing(history).
	All(ctx)
```

Load notes on Checkout and on its checks. Checkout's note says `"primary"`. Its latest check has the note `"timeout"`.

```go
checkNotes := dashboard.Check{}.WithNotes()
graph, err := monitors.
	WithNotes().
	WithChecks(checkNotes).
	ByID(ctx, checkout.ID)
```

</details>

<details>
<summary>Join checks and rank monitors by failures</summary>

Select just the monitor name and check status. Each failure produces a pair, so Checkout appears twice.

```go
type App struct{ Name string }
type Check struct{ Status string }

pairs, err := active.InnerJoinAs[App, Check](
	ctx, m.ID, failed, c.MonitorID,
)
```

For one row per monitor ID, group the failures. Checkout is the only monitor with at least two.

```go
ranked, err := failed.GroupBy(c.MonitorID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	Count(ctx)
```

</details>

<details>
<summary>Inspect the SQL without running the query</summary>

```go
statement, arguments, err := active.
	Filter(m.ID.NotIn(2, 3)).
	Inspect(ctx)
```

`statement` contains placeholders. `arguments` counts the three bound values, one for `Enabled` and two for the excluded IDs. To see every query a request runs, [enable query logging](docs/testing.md#see-which-sql-ran).

</details>

### Create a Monitor

Back in the [quick start](integration/examples/quickstart/main.go), create Checkout in an empty table. Pass a pointer so `Insert` can set `monitor.ID`.

```go
monitor := dashboard.Monitor{
	Name:    "Checkout",
	Enabled: true,
}
err := db.Query[dashboard.Monitor]().
	Insert(ctx, &monitor)
```

### Update One Field

Pause Checkout by ID. Select the field with `m` from the [first query](#quick-start).

```go
id := monitor.ID
err = db.Query[dashboard.Monitor]().
	UpdateOne(ctx, id, m.Enabled.Set(false))
```

`Set(false)` leaves the name and last status intact. If the ID matches no visible row, `UpdateOne` returns `sql.ErrNoRows`.

<details>
<summary>Save a check and its status in one transaction</summary>

In the [dashboard package](dashboard/check.go), both writes use `tx`. If the monitor is missing, the update fails and the insert rolls back.

```go
func RecordCheck(ctx context.Context, db orm.DB, monitorID int64, status string) error {
	return db.Transaction(ctx, func(tx orm.DB) error {
		check := Check{MonitorID: monitorID, Status: status}
		if err := tx.Query[Check]().Insert(ctx, &check); err != nil {
			return err
		}
		return tx.Query[Monitor]().UpdateOne(ctx, monitorID, Monitors().LastStatus.Set(status))
	})
}
```

</details>

<details>
<summary>Upsert by name and delete by ID</summary>

The [schema](dashboard/schema.sql) makes monitor names unique. Use `monitors` and `m` from [Find and Filter](#find-and-filter) to insert Worker. If Worker already exists, update only `Enabled`.

```go
worker := dashboard.Monitor{
	Name:    "Worker",
	Enabled: true,
}
saved, err := monitors.
	OnConflict(m.Name).
	Replace(m.Enabled).
	UpsertReturning(ctx, worker)
```

After checking `err`, delete the saved row by its ID. This model has no soft-delete column, so the delete is permanent.

```go
removed, err := monitors.
	WhereID(saved.ID).
	Delete(ctx)
```

See [bulk writes](docs/writes.md#insert-rows-and-children), [concurrent edits](docs/writes.md#defaults-and-concurrent-edits), and [soft deletes](docs/writes.md#delete-and-restore).

</details>

<a name="generate-a-model-package"></a>

## Installation

The core depends only on the Go standard library. With Go 1.27 or newer, install the released runtime and generator in your module.

```bash
go get goforj.dev/orm@v0.14.0
go install goforj.dev/orm/cmd/ormgen@v0.6.1
```

For the `Tagged(...).All(ctx)` example, [build the generator from this checkout](docs/sql.md#generate-the-sql-methods). The released `ormgen` v0.6.1 uses `account.sql` and `Tagged(ctx, 7, "gold")`.

[Generate models from your tables](docs/models.md) or [use existing structs](docs/models.md#preview-and-apply-the-changes). Commit the generated Go files so builds can run without a database.

Pass your `*sql.DB` to `orm.Open`. Your application still owns the pool.

```go
db := orm.Open(pool, orm.Config{
	Dialect: orm.SQLite,
})
```

Use `orm.Postgres` for PostgreSQL or `orm.MySQL` for MySQL and MariaDB. [Choose the same database when generating models](docs/models.md#start-with-your-tables).

<a name="where-to-start"></a>
<a name="query-index"></a>
<a name="query-cookbook"></a>
<a name="use-an-existing-database-stack"></a>

## Guides

| Guide | What you'll do |
| :--- | :--- |
| [Models](docs/models.md) | Create a SQLite app, map tables to structs, and declare relationships. |
| [Queries](docs/queries.md) | Filter rows, page through results, and load related records. |
| [Writes](docs/writes.md) | Save a check and its status in one transaction. |
| [SQL](docs/sql.md) | Turn a join into a Go method or run a one-off query. |
| [Testing](docs/testing.md) | Create fixtures, check results, and see which SQL ran. |
| [Sessions](SESSIONS.md) | Share a transaction with sqlc or GORM and scope queries to a tenant. |

[API reference](https://pkg.go.dev/goforj.dev/orm) · [Query methods](docs/query-methods.md) · [GORM comparison](docs/gorm-queries.md) · [Upgrade guide](GUIDE.md#existing-applications)

<details>
<summary>Browse all examples by topic</summary>

**[Generate a Model Package](docs/models.md)**

<a name="install-the-runtime-and-generator" href="docs/models.md#install-the-runtime-and-generator">Install the Runtime and Generator</a> · <a name="start-with-your-tables" href="docs/models.md#start-with-your-tables">Start with Your Tables</a> · <a name="declare-relationships" href="docs/models.md#declare-relationships">Declare Relationships</a> · <a name="preview-and-apply-the-changes" href="docs/models.md#preview-and-apply-the-changes">Preview and Apply the Changes</a> · <a name="run-your-generated-models" href="docs/models.md#run-your-generated-models">Run Your Generated Models</a> · <a name="keep-models-in-sync" href="docs/models.md#keep-models-in-sync">Keep Models in Sync</a> · <a name="field-storage" href="docs/models.md#field-storage">Field Storage</a> · <a name="compress-and-encrypt-fields" href="docs/models.md#compress-and-encrypt-fields">Compress and Encrypt Fields</a> · <a name="store-structs-maps-and-slices" href="docs/models.md#store-structs-maps-and-slices">Store Structs, Maps and Slices</a>

**[Query Cookbook](docs/queries.md)**

<a name="start-with-the-database-session" href="docs/queries.md#start-with-the-database-session">Start with the Database Session</a> · <a name="find-one-or-many" href="docs/queries.md#find-one-or-many">Find One or Many</a> · <a name="filter-a-boolean-column" href="docs/queries.md#filter-a-boolean-column">Filter a Boolean Column</a> · <a name="combine-predicates" href="docs/queries.md#combine-predicates">Combine Predicates</a> · <a name="page-and-stream" href="docs/queries.md#page-and-stream">Page and Stream</a> · <a name="load-relationships" href="docs/queries.md#load-relationships">Load Relationships</a> · <a name="filter-posts-and-comments" href="docs/queries.md#filter-posts-and-comments">Filter Posts and Comments</a> · <a name="combine-sibling-and-nested-loads" href="docs/queries.md#combine-sibling-and-nested-loads">Combine Sibling and Nested Loads</a> · <a name="load-nested-relationships" href="docs/queries.md#load-nested-relationships">Load Nested Relationships</a> · <a name="subqueries-and-joins" href="docs/queries.md#subqueries-and-joins">Subqueries and Joins</a> · <a name="select-fields-and-values" href="docs/queries.md#select-fields-and-values">Select Fields and Values</a> · <a name="aggregate-and-rank" href="docs/queries.md#aggregate-and-rank">Aggregate and Rank</a>

**[Write Records](docs/writes.md)**

<a name="write-in-a-transaction" href="docs/writes.md#write-in-a-transaction">Write in a Transaction</a> · <a name="choose-a-write-method" href="docs/writes.md#choose-a-write-method">Choose a Write Method</a> · <a name="when-hooks-run" href="docs/writes.md#when-hooks-run">When Hooks Run</a> · <a name="insert-rows-and-children" href="docs/writes.md#insert-rows-and-children">Insert Rows and Children</a> · <a name="update-selected-fields" href="docs/writes.md#update-selected-fields">Update Selected Fields</a> · <a name="handle-conflicts" href="docs/writes.md#handle-conflicts">Handle Conflicts</a> · <a name="defaults-and-concurrent-edits" href="docs/writes.md#defaults-and-concurrent-edits">Defaults and Concurrent Edits</a> · <a name="edit-relationships-and-composite-keys" href="docs/writes.md#edit-relationships-and-composite-keys">Edit Relationships and Composite Keys</a> · <a name="delete-and-restore" href="docs/writes.md#delete-and-restore">Delete and Restore</a> · <a name="reuse-prepared-statements" href="docs/writes.md#reuse-prepared-statements">Reuse Prepared Statements</a> · <a name="transactions-and-locks" href="docs/writes.md#transactions-and-locks">Transactions and Locks</a> · <a name="tables-without-keys" href="docs/writes.md#tables-without-keys">Tables without Keys</a> · <a name="route-a-read" href="docs/writes.md#route-a-read">Route a Read</a>

**[Write Queries in SQL](docs/sql.md)**

<a name="when-does-the-query-run" href="docs/sql.md#when-does-the-query-run">When Does the Query Run?</a> · <a name="add-a-join-to-a-model" href="docs/sql.md#add-a-join-to-a-model">Add a Join to a Model</a> · <a name="return-a-custom-result" href="docs/sql.md#return-a-custom-result">Return a Custom Result</a> · <a name="combine-rows-with-union" href="docs/sql.md#combine-rows-with-union">Combine Rows with UNION</a> · <a name="filter-by-a-boolean" href="docs/sql.md#filter-by-a-boolean">Filter by a Boolean</a> · <a name="filter-by-calendar-date" href="docs/sql.md#filter-by-calendar-date">Filter by Calendar Date</a> · <a name="return-both-sides-of-a-join" href="docs/sql.md#return-both-sides-of-a-join">Return Both Sides of a Join</a> · <a name="update-rows-with-named-parameters" href="docs/sql.md#update-rows-with-named-parameters">Update Rows with Named Parameters</a> · <a name="read-a-write-before-commit" href="docs/sql.md#read-a-write-before-commit">Read a Write Before Commit</a> · <a name="write-a-report-without-a-model" href="docs/sql.md#write-a-report-without-a-model">Write a Report without a Model</a> · <a name="generate-on-save-with-goforj" href="docs/sql.md#generate-on-save-with-goforj">Generate on Save with GoForj</a> · <a name="run-one-report-on-sqlite-and-mysql" href="docs/sql.md#run-one-report-on-sqlite-and-mysql">Run One Report on SQLite and MySQL</a> · <a name="rank-rows-in-sql" href="docs/sql.md#rank-rows-in-sql">Rank Rows in SQL</a> · <a name="generate-the-sql-methods" href="docs/sql.md#generate-the-sql-methods">Generate the SQL Methods</a> · <a name="use-explicit-sql" href="docs/sql.md#use-explicit-sql">Use Explicit SQL</a> · <a name="queries-that-need-sql" href="docs/sql.md#queries-that-need-sql">Queries That Need SQL</a>

**[Test and Debug Queries](docs/testing.md)**

<a name="test-a-query" href="docs/testing.md#test-a-query">Test a Query</a> · <a name="troubleshooting" href="docs/testing.md#troubleshooting">Troubleshooting</a> · <a name="handle-query-errors" href="docs/testing.md#handle-query-errors">Handle Query Errors</a> · <a name="see-which-sql-ran" href="docs/testing.md#see-which-sql-ran">See Which SQL Ran</a> · <a name="diagnose-common-surprises" href="docs/testing.md#diagnose-common-surprises">Diagnose Common Surprises</a> · <a name="measure-query-cost" href="docs/testing.md#measure-query-cost">Measure Query Cost</a>

[Supported operations](docs/coverage.md) · [GoForj development workflow](docs/sql.md#generate-on-save-with-goforj) · [Sharing a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc) · [Migrating from GORM](SESSIONS.md#migrate-one-gorm-operation) · [Tenant isolation](SESSIONS.md#enforce-visibility)

</details>

## Performance

[Compare six clients on four databases](https://goforj.dev/performance#bench-database) by time, throughput, allocations, and bytes per operation.

With a fixed in-memory driver, reading 100 rows took 12.97 µs with GoForj ORM, 11.81 µs with handwritten SQL and 47.89 µs with GORM. These measurements isolate the Go client and exclude server execution, network latency, and disk I/O.

<details>
<summary>Client benchmarks and methodology</summary>

| Client work | database/sql | GORM | GoForj ORM | Allocations per op, GORM / GoForj |
|---|---:|---:|---:|---:|
| Look up one record | 663 ns | 2.35 µs | 999 ns | 52 / 13 |
| Read 100 rows | 11.81 µs | 47.89 µs | 12.97 µs | 634 / 21 |
| Read 1,000 rows | 93.15 µs | 410.61 µs | 99.78 µs | 6,039 / 25 |
| Load 8 parents with 4 children each | 5.96 µs | 27.30 µs | 6.38 µs | 431 / 35 |
| Dispatch an update | 129 ns | 1.78 µs | 521 ns | 44 / 8 |

Each result is the median of 12 samples on an Apple M4 Max with Go 1.27.5, four Go CPUs, GORM v1.31.2, and GoForj ORM v0.14.0. The [fixed driver](benchmarks/isolated/driver_test.go) returns the same rows to every client.

[All 19 workloads](benchmarks/isolated/RESULTS.md) · [Raw samples](benchmarks/isolated/samples.csv) · [Reproduce the comparison](benchmarks/README.md) · [Batch inserts](benchmarks/README.md#compare-batch-inserts) · [Earlier database results](RESULTS.md)

</details>

## Development

Run `make example` from the repository root. See the [development checks](DESIGN.md#running-the-checks) and [module guide](MODULES.md) for tests and optional dependencies.

[MIT license](LICENSE) · [CI](https://github.com/goforj/orm/actions/workflows/ci.yml) · [Security checks](https://github.com/goforj/orm/actions/workflows/security.yml)
