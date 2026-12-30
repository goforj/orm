# GoForj ORM

<img align="right" src="https://raw.githubusercontent.com/goforj/orm/main/docs/assets/logo.png" width="94" alt="GoForj ORM">

Write type-safe queries in Go or SQL. Keep your `*sql.DB`.

<p>
  <a href="https://pkg.go.dev/goforj.dev/orm"><img src="https://pkg.go.dev/badge/goforj.dev/orm.svg" alt="Go Reference"></a>
  <a href="https://github.com/goforj/orm/releases/tag/v0.14.0"><img src="https://img.shields.io/badge/version-v0.14.0-blue" alt="Version v0.14.0"></a>
</p>

[Run the example](#run-the-example) · [Install](#installation) · [Guides](#guides) · [Benchmarks](#performance)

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

You write the [Monitor struct](dashboard/monitor.go). `ormgen` generates `Monitors()` and `WithChecks()`. If you pass `"yes"` to `m.Enabled.Eq`, Go catches the type error at compile time.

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

One query returns a `[]Summary` with a count for each monitor, including zero. The example returns `Summary{Name: "Checkout", Checks: 1}` for Checkout.

### Update One Field

To pause a monitor, pass its ID and the field to change.

```go
err = db.Query[dashboard.Monitor]().
	UpdateOne(ctx, id, m.Enabled.Set(false))
```

`Set(false)` disables the monitor and leaves its name and last status intact. If the ID matches no visible row, `UpdateOne` returns `sql.ErrNoRows`.

<a name="generate-a-model-package"></a>

## Installation

The core depends only on the Go standard library. Install the runtime and `ormgen` in your Go module with Go 1.27 or newer.

```bash
go get goforj.dev/orm@v0.14.0
go install goforj.dev/orm/cmd/ormgen@v0.6.1
```

[Generate models from your tables](docs/models.md) or [use existing structs](docs/models.md#preview-and-apply-the-changes). Commit the generated Go files so builds can run without a database.

Pass your `*sql.DB` to `orm.Open`. Your application still owns the pool.

```go
db := orm.Open(pool, orm.Config{
	Dialect: orm.SQLite,
})
```

Use `orm.Postgres` for PostgreSQL or `orm.MySQL` for MySQL and MariaDB. [Choose the same database when generating models](docs/models.md#start-with-your-tables).

## Write Queries in SQL

A SQL file can add a method to a model. In [account.sql](integration/examples/modelsql/account.sql), the comment `-- name: Tagged :many` gives the join its [Go method](docs/sql.md#add-a-join-to-a-model).

```go
accounts := db.Query[modelsql.Account]()
gold, err := accounts.Tagged(ctx, 7, "gold")
```

The query returns Acme and Elm, the two accounts tagged `gold` for tenant 7. You can also [generate a report without a model](docs/sql.md#write-a-report-without-a-model).

<a name="where-to-start"></a>
<a name="query-index"></a>
<a name="query-cookbook"></a>
<a name="use-an-existing-database-stack"></a>

## Guides

| Guide | What you'll do |
| :--- | :--- |
| [Models](docs/models.md) | Create a SQLite app, map tables to structs, and declare relationships. |
| [Queries](docs/queries.md) | Filter rows, page through results, and load related records. |
| [Writes](docs/writes.md) | Save a check and update its monitor in one transaction. |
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

<a name="write-a-report-without-a-model" href="docs/sql.md#write-a-report-without-a-model">Write a Report without a Model</a> · <a name="generate-on-save-with-goforj" href="docs/sql.md#generate-on-save-with-goforj">Generate on Save with GoForj</a> · <a name="run-one-report-on-sqlite-and-mysql" href="docs/sql.md#run-one-report-on-sqlite-and-mysql">Run One Report on SQLite and MySQL</a> · <a name="add-a-join-to-a-model" href="docs/sql.md#add-a-join-to-a-model">Add a Join to a Model</a> · <a name="return-a-custom-result" href="docs/sql.md#return-a-custom-result">Return a Custom Result</a> · <a name="return-both-sides-of-a-join" href="docs/sql.md#return-both-sides-of-a-join">Return Both Sides of a Join</a> · <a name="rank-rows-in-sql" href="docs/sql.md#rank-rows-in-sql">Rank Rows in SQL</a> · <a name="update-rows-with-named-parameters" href="docs/sql.md#update-rows-with-named-parameters">Update Rows with Named Parameters</a> · <a name="read-a-write-before-commit" href="docs/sql.md#read-a-write-before-commit">Read a Write Before Commit</a> · <a name="generate-the-sql-methods" href="docs/sql.md#generate-the-sql-methods">Generate the SQL Methods</a> · <a name="use-explicit-sql" href="docs/sql.md#use-explicit-sql">Use Explicit SQL</a> · <a name="queries-that-need-sql" href="docs/sql.md#queries-that-need-sql">Queries That Need SQL</a>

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
