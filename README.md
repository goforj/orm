<p align="center">
  <img src="https://raw.githubusercontent.com/goforj/orm/main/docs/assets/logo.png" width="210" alt="GoForj ORM">
</p>

<p align="center">Write queries in Go or SQL. Keep your <code>database/sql</code> pool.</p>

<p align="center">
  <a href="https://pkg.go.dev/goforj.dev/orm"><img src="https://pkg.go.dev/badge/goforj.dev/orm.svg" alt="Go Reference"></a>
  <a href="https://github.com/goforj/orm/releases/tag/v0.12.0"><img src="https://img.shields.io/badge/version-v0.12.0-blue" alt="Version v0.12.0"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License MIT"></a>
  <a href="https://github.com/goforj/orm/actions/workflows/ci.yml"><img src="https://github.com/goforj/orm/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/goforj/orm/actions/workflows/security.yml"><img src="https://github.com/goforj/orm/actions/workflows/security.yml/badge.svg" alt="Security"></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/core-1.27%2B-blue?logo=go" alt="Core requires Go 1.27 or newer"></a>
</p>

<p align="center">
  <a href="#run-the-example">Run the example</a> ·
  <a href="#write-queries-in-sql">SQL files</a> ·
  <a href="#generate-a-model-package">Generate models</a> ·
  <a href="#query-index">Query cookbook</a> ·
  <a href="#field-storage">Field storage</a> ·
  <a href="#troubleshooting">Troubleshooting</a> ·
  <a href="https://pkg.go.dev/goforj.dev/orm">API reference</a>
</p>

Use the same Go API for record lookups, handwritten joins, and reports that span several tables.

| Start with | Call from Go | Result |
| --- | --- | --- |
| [A Go model](#generate-a-model-package) | `accounts.ByID(ctx, 1)` | One account |
| [A join in account.sql](#add-a-join-to-a-model) | `accounts.Tagged(ctx, 7, "gold")` | A slice of accounts |
| [A dashboard.sql file without a model](#write-a-report-without-a-model) | `db.Query[analytics.Dashboard]().ByTag(ctx, 7)` | One count per tag |

[Write a query in SQL](#write-queries-in-sql) and call it through `db.Query`. Attach it to a model or give a report its own result type. You can also [run inline SQL](#use-explicit-sql) or [share a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc).

**[Performance](#performance)** · With a fixed in-memory driver, reading 100 rows took 13.23 µs with GoForj ORM, 11.85 µs with handwritten SQL and 47.45 µs with GORM. [Compare 19 workloads](benchmarks/isolated/RESULTS.md) or [compare six clients on four databases](https://goforj.dev/performance#bench-database).

## Quick start

Load a page of enabled monitors and their checks. The [SQLite example](integration/examples/quickstart/main.go) uses an open `*sql.DB`, a request context, and the [dashboard models](dashboard). It returns up to 50 monitors, highest ID first.

```go
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
active := db.Query[dashboard.Monitor]().
	Filter(dashboard.Monitors().Enabled.Eq(true)).
	Sort(dashboard.Monitors().ID.Desc()).
	Limit(50)

monitors, err := active.WithChecks().All(ctx)
```

**Two queries for a full page.** The first query selects the page. The second loads checks for every monitor on it. A monitor with 100 checks still takes one slot. Reading `monitor.Checks` later runs no SQL.

`dashboard.Monitor` is your Go struct. `ormgen` generates `dashboard.Monitors()` from it. Type `dashboard.Monitors().` to see the columns in your editor. Go checks the values you pass to each filter.

### Summarize the same page

If the dashboard only needs counts, reuse `active` and change the result type. The filter, sort order, and page size stay the same.

```go
type Summary struct {
	Name   string
	Checks int64
}

summaries, err := active.Report[Summary]().
	WithCount(dashboard.Monitor{}.WithChecks()).
	All(ctx)
```

**One query for the counts.** The database counts the checks and returns one row per monitor. A monitor with no checks gets a count of zero. The result is a `[]Summary`. The struct needs no tags or code generation.

### Run the example

With Go 1.27 or newer, run the example from the repository root. It creates an in-memory SQLite database, records a successful check for Checkout, and verifies the count. The last two lines show [notes on the monitor and its check](#load-nested-relationships).

```sh
go -C integration run ./examples/quickstart
# Checkout up
# Checkout Production
# up HTTP 200
```

### Where to start

| What you have | Next step |
| --- | --- |
| A fresh ORM checkout | [Build a SQLite app](#generate-a-model-package) and [run its first query](#run-your-generated-models). |
| Tables and an existing `*sql.DB` | [Generate models](#install-the-runtime-and-generator) and pass the pool to `orm.Open`. Your app still owns the pool. |
| Go structs that already map to tables | [Install the tools](#install-the-runtime-and-generator), skip `make:model`, and declare any [relationships without foreign keys](#declare-relationships). |
| A GoForj Project | [Generate typed methods on save](#generate-on-save-with-goforj) with `forj dev`. |
| A reusable SQL query | [Generate a method on a model](#add-a-join-to-a-model) or [write a report without a model](#write-a-report-without-a-model). |
| A one-off query or an existing sqlc client | [Scan into a Go struct](#use-explicit-sql) or [share a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc). |
| An application using GORM | [Compare query methods](docs/gorm-queries.md) and [migrate one operation](SESSIONS.md#migrate-one-gorm-operation), then [check the stored rows](GUIDE.md#verify-a-migration). |
| An older GoForj ORM release | [Check the upgrade steps](GUIDE.md#existing-applications) before regenerating bindings. |

## Query index

[Look up a method](docs/query-methods.md) · [Compare GORM queries](docs/gorm-queries.md) · [See supported operations](docs/coverage.md)

| Task | Start here |
| --- | --- |
| Find records | [Lookups](#find-one-or-many), [filters](#combine-predicates), [pagination and streaming](#page-and-stream) |
| Follow relationships | [Nested loads and child filters](#load-relationships), [joins and subqueries](#subqueries-and-joins) |
| Build reports | [Projections and distinct values](#select-fields-and-values), [grouping and aggregates](#aggregate-and-rank) |
| Write rows | [Choose a write method](#choose-a-write-method), [inserts](#insert-rows-and-children), [selected updates](#update-selected-fields), [conflict handling](#handle-conflicts) |
| Coordinate changes | [Defaults and revisions](#defaults-and-concurrent-edits), [relationship edits](#edit-relationships-and-composite-keys), [deletion](#delete-and-restore) |
| Control execution | [Transactions and locks](#transactions-and-locks), [tables without keys](#tables-without-keys), [routing](#route-a-read) |
| Control which rows are visible | [Tenant policies](SESSIONS.md#enforce-visibility), [soft deletion and restore](#delete-and-restore) |
| Customize model behavior | [Record hooks](#when-hooks-run), [session callbacks](SESSIONS.md#choose-callback-scope) |
| Map stored values | [Compression and encryption](#compress-and-encrypt-fields), [JSON and custom codecs](#store-structs-maps-and-slices) |
| Verify a query | [Handle errors](#handle-query-errors), [test fixtures](#test-a-query), [SQL logging](#see-which-sql-ran), [query cost](#measure-query-cost) |
| Use SQL directly | [Generate methods from SQL files](#write-queries-in-sql), [Map SQL results to structs](#use-explicit-sql), [derived tables and unions](#queries-that-need-sql) |

## Write in a transaction

The [quick start](#quick-start) creates Checkout before it reads the page. Pass a pointer to `Insert` so it can set `monitor.ID`.

```go
monitor := dashboard.Monitor{Name: "Checkout", Enabled: true}
if err := db.Query[dashboard.Monitor]().Insert(ctx, &monitor); err != nil {
	return err
}
```

When a check finishes, save the history row and update the monitor's status together. The [dashboard package](dashboard/check.go) uses the same `tx` for both writes.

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

If the monitor is missing, `UpdateOne` returns `sql.ErrNoRows` and the transaction rolls back the check. `LastStatus.Set(status)` writes only the status, even when the value is an empty string.

For multiple rows, see [bulk inserts, upserts, and updates](GUIDE.md#write-records).

### Choose a write method

If a request changes one field, write that field explicitly. Saving a partially populated struct can replace other columns with Go zero values.

| Intent | Method | Behavior |
| --- | --- | --- |
| Create a row | [`Insert`](#insert-rows-and-children) | Pass a pointer to receive the generated ID. Use `InsertReturning` to read back stored defaults. |
| Save a complete model | [`Save`](#update-selected-fields) | An unset generated key inserts. An existing key must match a visible row. A missing row does not trigger a fallback insert. |
| Change one row by key | [`UpdateOne`](#update-selected-fields) | Write only the assignments you supply. Use `SetNull()` to clear a nullable value. |
| Change several rows | [`Filter(...).Update`](#update-selected-fields) | Apply one change to every match. Use `UpdateEach` for different changes per key. |
| Create or update by a unique key | [`OnConflict`](#handle-conflicts) | Choose whether to keep the existing row, ignore a duplicate, or replace selected fields. |
| Remove a row | [`DeleteRecord` or `Delete`](#delete-and-restore) | Use `DeleteRecord` for record callbacks. Use a filtered `Delete` for a set of rows. |

### When hooks run

Use [model callbacks](SESSIONS.md#choose-callback-scope) when a rule needs the whole record. For example, `BeforeSave` can inspect a second field before a create or save. An `AfterSave` error can still roll back the write.

`UpdateOne` and filtered `Update` skip record callbacks. [Field storage rules](#field-storage) still apply to typed assignments. A field that always needs encryption belongs in `Fields`. If encryption depends on a second field, use a complete record and a hook for every write to that value.

## Test a query

Import `goforj.dev/orm/ormtest` in your test file. With an empty test database and the monitors table in place, insert a fixture and look it up by its generated key.

```go
row := ormtest.Insert(t, db, dashboard.Monitor{Name: "edge", Enabled: true})
q := db.Query[dashboard.Monitor]()
ormtest.RequireExists(t, q.WhereID(row.ID))
got := ormtest.First(t, q.WhereID(row.ID))
if got.Name != row.Name {
	t.Fatalf("name = %q, want %q", got.Name, row.Name)
}
```

`First` fails the test if no row matches. Use `All` when an empty result is valid. To check a query without loading rows, use `RequireExists`, `RequireMissing` or `RequireCount`. A query error fails all three checks.

Inside a transaction, pass `tx` to `Insert` and build queries from `tx` to see uncommitted writes. The [transaction test](integration/ormtest_test.go) checks that the inserted row disappears after rollback.

## Load nested relationships

Checkout and its check both have ID 1. Their notes share a table, so the [relationship declarations](#declare-relationships) also match the owner kind. The outer `WithNotes()` loads "Production" for Checkout. The nested one loads "HTTP 200" for its check.

```go
page, err := active.
	WithChecks(dashboard.Check{}.WithNotes()).
	WithNotes().
	All(ctx)
if err != nil {
	return err
}

for _, monitor := range page {
	for _, note := range monitor.Notes {
		fmt.Println(monitor.Name, note.Body)
		// Checkout Production
	}
	for _, check := range monitor.Checks {
		for _, note := range check.Notes {
			fmt.Println(check.Status, note.Body)
			// up HTTP 200
		}
	}
}
```

This example runs four queries, one each for monitors, checks, check notes, and monitor notes. The ORM skips empty branches and splits large sets of IDs into batches. See [loading and filtering relationships](GUIDE.md#read-a-graph) for batch limits, counts, and pagination.

## Generate a model package

The core package uses only the Go standard library and requires Go 1.27 or newer. Your app supplies the SQL driver and owns the connection pool. The generator reads a database where you have already applied your migrations.

For a new example app, start at the root of the [ORM checkout](https://github.com/goforj/orm) with the `sqlite3` CLI installed. These commands create a temporary module and three empty tables. Keep the same shell for the rest of the walkthrough.

```sh
repo="$PWD"
app=$(mktemp -d)
cd "$app"
go mod init example.com/app
export ORM_DATABASE="$app/monitor.sqlite"
sqlite3 "$ORM_DATABASE" < "$repo/dashboard/schema.sql"
```

For an existing application, start in its module root instead. Set `ORM_DATABASE` to the SQLite file or connection string for your migrated development database.

### Install the runtime and generator

```sh
go get goforj.dev/orm@v0.12.0
go install goforj.dev/orm/cmd/ormgen@v0.6.1
```

Make sure the Go binary directory is on your `PATH`. Run `ormgen -h` to check the installation. The CLI and runtime have [separate module versions](MODULES.md).

### Start with your tables

Match the runtime dialect to the database you use for generation. For a [server connection](GUIDE.md#generate-a-model-package), pass the driver flag to both `make:model` and `sync`.

| Database | Generator flag | Runtime dialect |
| --- | --- | --- |
| SQLite | `-driver sqlite` (default) | `orm.SQLite` |
| PostgreSQL | `-driver postgres` | `orm.Postgres` |
| MySQL or MariaDB | `-driver mysql` | `orm.MySQL` |

Create one Go model for each [example table](dashboard/schema.sql). If your models already define a literal `TableName() string` method, skip `make:model` for those tables.

```sh
ormgen make:model -dir internal/monitoring/dashboard -table monitors
ormgen make:model -dir internal/monitoring/dashboard -table checks
ormgen make:model -dir internal/monitoring/dashboard -table notes
```

### Declare relationships

The generator infers supported foreign keys. Here, `checks.monitor_id` has no foreign key constraint. Use `HasMany` to link a monitor to its checks. For notes, `MorphMany` matches both the owner ID and the owner kind.

Add `import "goforj.dev/orm"` to both model files. In `internal/monitoring/dashboard/monitor.go`, add the monitor relationships.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

In `internal/monitoring/dashboard/check.go`, use the same note fields with the owner kind `"check"`.

```go
func (Check) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}
```

When two kinds point to the same owner type, give the second relationship its own [inverse field](GUIDE.md#relationships).

### Preview and apply the changes

New models already include `//orm:columns`. For an existing model, place the directive above the struct and run sync to generate the plural selectors and `Columns()`. Sync identifies the model by its literal `TableName()` method. Ordinary result structs need neither.

From the module root, run the first command and review the diff. The second command writes the changes. If you are using the example module, keep `ORM_DATABASE` set for the program below.

```sh
ormgen sync -dir internal/monitoring/dashboard -diff
ormgen sync -dir internal/monitoring/dashboard
go mod tidy
ormgen sync -dir internal/monitoring/dashboard -check
```

The [dashboard model](dashboard/monitor.go) shows the two relationship fields that sync adds.

```go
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
```

Keep application fields and methods outside the markers. Sync owns the marked fields and one [queries_gen.go](dashboard/queries_gen.go) per package. That file provides `Query`, `WithChecks`, and `WithNotes`. The next sync removes it if you delete the last model.

### Run your generated models

In the example module, save the following [program](testdata/nativeapp/firstquery/main.go) as `main.go`. It uses the unique index on `monitors.name` to find or create Checkout. The `ByID` call reads that monitor and loads its checks.

```go
// Command firstquery creates a monitor once and reads its check history.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	"example.com/app/internal/monitoring/dashboard"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// main reports errors after the application has closed its pool.
func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// run uses the same SQLite file that ormgen inspected.
func run(ctx context.Context) error {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	monitors := db.Query[dashboard.Monitor]()
	checkout, err := monitors.OnConflict(dashboard.Monitors().Name).
		FindOrCreate(ctx, dashboard.Monitor{Name: "Checkout", Enabled: true})
	if err != nil {
		return err
	}

	row, err := monitors.WithChecks().ByID(ctx, checkout.ID)
	if err != nil {
		return err
	}
	fmt.Printf("%s has %d checks\n", row.Name, len(row.Checks))
	// Checkout has 0 checks
	return nil
}
```

Install the example's SQLite driver and run the program twice. Each run prints the same line. The second run reuses the existing row.

```sh
go get goforj.dev/sqlite@v1.0.0
go run .
# Checkout has 0 checks
go run .
# Checkout has 0 checks
```

If you use another module path, change the `example.com/app` prefix in the import. In a server, open the pool once at startup, pass `orm.DB` to the code that runs queries, and close the pool at shutdown.

### Keep models in sync

After a migration, update the Go fields you want to map. A model can omit database columns. For a renamed column, rename the Go field or add a trailing mapping comment such as `//orm:column display_name`. Preview the diff, run `ormgen sync`, and commit the model and generated changes together.

In CI, apply migrations to a test database and run `ormgen sync -dir internal/monitoring/dashboard -check` against it. The check reports stale bindings without editing files. See [assigned keys and tables without primary keys](GUIDE.md#assigned-keys-and-tables-without-primary-keys) for schemas without an auto-generated ID.

## Field storage

Declare how a field is stored in the model's `Fields` method. Your application reads and writes the original Go value. Run `ormgen sync` after changing a declaration. Use `ormgen sync -check` in CI to catch stale mappings.

### Compress and encrypt fields

The [Document model](integration/catalog/document.go) keeps `Slug` searchable, compresses `Notes`, and encrypts `Secret`. It compresses `Body` before encryption.

```go
func (m Document) Fields(f orm.Fields) {
	f.Field(m.Notes).Compress()
	f.Field(m.Secret).Encrypt()
	f.Field(m.Body).Compress().Encrypt()
}
```

Supply the providers when you open the database.

```go
db := orm.Open(pool, orm.Config{
	Dialect:     orm.Postgres,
	Compression: compressor,
	Encryption:  cipher,
})
```

Implement [Compression and Encryption](storage.go) with concurrency-safe providers. Each method takes `[]byte` and returns `([]byte, error)`. Bound the decompressed size. The application owns keys and the stored format. To override a default, pass a package-level provider such as `f.Field(m.Secret).Encrypt(tenantCipher)`. Missing providers fail the operation.

If the generated rules disagree with the model, mapped reads and writes fail until you regenerate. Record hooks see logical values. Typed updates and bulk writes apply the same rules even when they skip record hooks.

- Map `string` to variable-length text such as `TEXT` for base64 output. Map `[]byte` to a binary column such as `BLOB` or PostgreSQL `BYTEA`. Both Go types accept pointers. SQL NULL bypasses both operations.
- Keep primary keys, relationship keys, filters, ordering and grouping on ordinary columns. You can still check an encoded column for NULL.
- Size columns for the encoded payload. Migrate existing rows and database defaults before enabling a rule. Raw SQL reads and writes the stored representation directly.

### Store structs, maps and slices

Keep the Go types on the [Envelope model](integration/catalog/envelope.go). The settings use a `Preferences` struct, metadata uses a `map[string]string`, and labels use a `[]string`. The optional backup uses a package-level XML codec.

```go
func (m Envelope) Fields(f orm.Fields) {
	f.Field(m.Settings).JSON()
	f.Field(m.Metadata).JSON().Compress().Encrypt()
	f.Field(m.Labels).JSON()
	f.Field(m.Backup).Codec(xmlCodec).Compress()
}
```

Choose one serializer per field. Writes serialize the value before compression and encryption. Reads reverse those steps.

| Declaration | Column | Stored value |
| --- | --- | --- |
| `.JSON()` | `JSON`, `JSONB` or variable-length text | Readable JSON |
| `.JSON()` | Binary | UTF-8 JSON bytes |
| JSON with compression or encryption, or `.Codec(...)` | Binary | Output bytes |
| JSON with compression or encryption, or `.Codec(...)` | Variable-length text | Base64 of the output bytes |

On SQLite, use `TEXT` for readable JSON. SQLite can round large numbers in a column declared as `JSON`. For that column type, the ORM binds a top-level number as UTF-8 bytes with leading whitespace so SQLite preserves the digits and reads the value as JSON text. Objects and arrays stay readable. Run `ormgen sync` after changing column types.

When you read JSON into `any`, including values in `map[string]any`, the ORM uses `json.Number` to preserve large integers. Use `Int64()` or `Float64()` when you need a numeric value. Typed fields keep their declared Go types.

A nil map, slice or pointer writes SQL NULL. Empty maps and slices stay distinct from NULL. For example, an empty `[]string` becomes `[]` and an empty `[]byte` becomes the JSON string `""`. Use an ordinary column for values you need to filter or sort.

Implement [Codec](serialization.go) with `Marshal(any) ([]byte, error)` and `Unmarshal([]byte, any) error`. The [XML example](integration/catalog/envelope.go) receives a `Preferences` value on writes and a fresh `*Preferences` on reads. Use the same Go type or its pointer in a custom codec projection. The [round-trip test](integration/serialization_test.go) checks the stored bytes and typed updates.

## Query cookbook

Use selectors inline for short queries. When a query refers to several columns or models, name each set of columns after its model. The examples use `m := dashboard.Monitors()` and `c := dashboard.Checks()`. Using a column from the wrong model [fails to compile](testdata/nativeapp/invalid.go.txt). Check `err` before using each result. The [runnable tests](integration/cookbook_test.go) include setup, error handling, and expected rows.

<a id="start-with-the-model"></a>

### Start with the database session

Run the [cookbook tests](integration/cookbook_test.go) from this checkout with `go -C integration test -run Cookbook -count=1 .`. The default run uses in-memory SQLite. To run the portable reads and writes plus the server-only lock example, use `./scripts/test-postgres ./integration -run TestCookbook` or `./scripts/test-mysql ./integration -run TestCookbook` with Docker.

Start with `ctx`, an open `db`, and two [dashboard models](dashboard). The fixture has two enabled monitors and one disabled monitor. Checkout has three checks, Search has one, and Worker has none.

```go
monitors := db.Query[dashboard.Monitor]()
checks := db.Query[dashboard.Check]()
active := monitors.Filter(dashboard.Monitors().Enabled.Eq(true))
failed := checks.Filter(dashboard.Checks().Status.Eq("down"))
```

Start each query on the session that should run it. Use the plural selectors inline to filter or sort by a column. Existing `dashboard.Monitor{}.Query(db)` and `dashboard.Monitor{}.Columns()` calls still work. If your package already defines `Monitors`, sync keeps that name available to your code and reports the conflict. Use `dashboard.Monitor{}.Columns()` in that case.

Each query is reusable. Adding a filter to `active` leaves `monitors` unchanged. Pass a query through a Go function to reuse a scope.

```go
outages := func(q dashboard.MonitorQuery) dashboard.MonitorQuery {
	return q.Filter(dashboard.Monitors().LastStatus.Eq("down"))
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
latest, err := failed.Sort(dashboard.Checks().ID.Desc()).First(ctx)
```

Fetch a set of keys in a predictable order. An empty ID slice matches nothing.

```go
ids := []int64{1, 2}
rows, err := monitors.
	WhereIDs(ids).
	Sort(dashboard.Monitors().Name.Asc()).
	All(ctx)
```

Check whether any row matches without loading the model.

```go
found, err := failed.
	Filter(dashboard.Checks().MonitorID.Eq(checkout.ID)).
	Exists(ctx)
```

Count all matching rows before adding an order, limit, offset, or preload.

```go
total, err := failed.Count(ctx)
```

### Filter a Boolean column

Use `enabled.Eq(value)` to bind a query parameter. When a query always selects enabled or disabled monitors, you can use a fixed SQL constant.

```go
enabled := dashboard.Monitors().Enabled
running := monitors.Filter(orm.IsTrue(enabled))
paused := monitors.Filter(orm.IsFalse(enabled))
```

If a request supplies a Go `bool` named `wantEnabled`, use `EqBoolLiteral` to choose the SQL constant at runtime. This lets PostgreSQL see the value when it plans the query, which can help it use a matching partial index.

```go
matching := monitors.Filter(orm.EqBoolLiteral(enabled, wantEnabled))
```

All three helpers require a Boolean column and exclude NULL. Use `IsNull()` to select missing values. PostgreSQL sees `= TRUE` or `= FALSE`. MySQL, MariaDB, and SQLite compare with `1` or `0`. Each value produces distinct SQL text and appears in SQL logs. Keep `Eq` for enum mappings, custom driver conversions or values that should stay out of the SQL text.

### Combine predicates

Use `And` and `Or` to group conditions. Here the enabled and status filters apply to both alternatives. Keep `WhereAny` for branches built from separate queries.

```go
m := dashboard.Monitors()
checkoutName := m.ID.Between(1, 2).And(m.Name.Like("Che%"))
matches, err := active.
	Filter(
		checkoutName.Or(m.OwnerID.IsNull()),
		m.LastStatus.NotIn("idle", "paused"),
	).
	All(ctx)
```

Match each monitor with a specific status. Two independent `In` filters would also return the other combinations. The ORM compiles matching groups of equality checks into a single row comparison with `IN`.

```go
c := dashboard.Checks()
primary := c.MonitorID.Eq(1).And(c.Status.Eq("down"))
secondary := c.MonitorID.Eq(2).And(c.Status.Eq("up"))
selectedChecks, err := checks.
	Filter(primary.Or(secondary)).
	Sort(c.ID.Asc()).
	All(ctx)
```

Compare a nullable ID with ordinary numbers. Use `IsNull()` for monitors without an owner and `IsNotNull()` for monitors with one.

```go
assigned, err := active.Filter(m.OwnerID.In(9, 12)).All(ctx)
```

Nullable strings support `Like`, `NotLike`, `Matches`, `Trim`, `Upper`, and `Lower`. The result of a text transformation stays nullable.

Compare two columns, normalize a name, and set the placement of nulls.

```go
named, err := monitors.
	Filter(
		m.ID.Compare(orm.LT, m.OwnerID),
		m.Name.Trim().Lower().Eq("checkout"),
	).
	Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc()).
	All(ctx)
```

Use `Eq`, `Ne`, `Gt`, `Gte`, `Lt`, `Lte`, `Between`, `In`, `NotIn`, `IsNull`, and `IsNotNull` on mapped columns. An empty `NotIn` adds no restriction. It cannot authorize a write on its own.

Order by the owner ID when present and fall back to the monitor ID when it is NULL.

```go
effective := m.OwnerID.Coalesce(m.ID)
sorted, err := active.Sort(effective.Asc(), m.ID.Asc()).All(ctx)
```

Inspect a parameterized statement before execution. The second result counts arguments and keeps values private.

```go
statement, arguments, err := active.Filter(m.ID.NotIn(2, 3)).Inspect(ctx)
```

Call `Inspect` on a report or a grouped count to review its projection, filters, and grouping without fetching rows.

```go
groups := failed.GroupBy(c.MonitorID).HavingAtLeast(2).OrderByCountDesc()
statement, arguments, err = groups.Inspect(ctx)
```

### Page and stream

Return one page and the matching total. The count and page are separate reads. Use a transaction with the isolation your snapshot needs.

```go
page, count, err := active.
	Sort(m.ID.Asc()).
	Offset(1).
	Limit(1).
	AllWithCount(ctx)
```

For a continuation, keep the same filters and order. Pass the last row back only when another page exists.

```go
ordered := active.
	Sort(m.OwnerID.Asc().NullsLast(), m.ID.Desc()).
	Limit(1)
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

Start with the model you want back. In the [blog example](benchmarks/models/blog/models.go), a blog has many posts and each post has many comments.

For a public feed, start with published posts. The ORM loads the page in one query and the comments for all 20 posts in a second query.

```go
posts, err := db.Query[blog.Post]().
	Filter(blog.Posts().Published.Eq(true)).
	Sort(blog.Posts().ID.Desc()).
	Limit(20).
	WithComments().
	All(ctx)
```

For an editor’s archive, start with one blog. This loads all its posts, including drafts, and attaches the comments to each post.

```go
archive, err := db.Query[blog.Blog]().
	WithPosts(blog.Post{}.WithComments()).
	ByID(ctx, blogID)
```

Read the discussion for a post from `archive.Posts[i].Comments`. The [relationship benchmarks](benchmarks/models/README.md#load-posts-and-comments) measure both query shapes on PostgreSQL and SQLite.

#### Filter posts and comments

Load the newest comment **per post**. The limit on the relationship applies separately to each post. Published posts with no comments stay in the feed.

```go
published := db.Query[blog.Post]().Filter(blog.Posts().Published.Eq(true))
comments := blog.Post{}.WithComments()
withLatest, err := published.
	With(comments.Sort(blog.Comments().ID.Desc()).Limit(1)).
	Sort(blog.Posts().ID.Desc()).
	Limit(20).
	All(ctx)
```

Find posts with at least two comments and load the discussion. Drop `WithComments()` if you only need the posts.

```go
discussed, err := published.
	WhereHasAtLeast(comments, 2).
	WithComments().
	All(ctx)
```

Find posts still waiting for their first comment.

```go
unanswered, err := published.WhereMissing(comments).All(ctx)
```

To return the full discussion when one comment matches a search, filter the posts with `WhereHas` and load the unfiltered comments.

```go
matching := comments.Filter(blog.Comments().Body.Like("%Thanks%"))
threads, err := published.
	WhereHas(matching).
	WithComments().
	All(ctx)
```

Find blogs with at least one published post that has comments. This query returns blogs alone.

```go
activePosts := blog.Blog{}.WithPosts().
	Filter(blog.Posts().Published.Eq(true)).
	WhereHas(comments)
blogs, err := db.Query[blog.Blog]().WhereHas(activePosts).All(ctx)
```

#### Combine sibling and nested loads

In the dashboard example, notes on a monitor and notes on a check share a table and use different owner kinds.

```go
graph, err := monitors.
	WithNotes().
	WithChecks(dashboard.Check{}.WithNotes()).
	ByID(ctx, checkout.ID)
```

Repeated loads of the same path share a query and retain nested children. If filters, order, or limits conflict, build one path with the intended scope.

<details>
<summary>Apply the same filters to the monitoring dashboard</summary>

Load the newest matching child **per parent**. The order and limit belong to the relationship. A parent with no match stays in the result.

```go
down := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("down"))
withLatest, err := active.
	With(down.Sort(c.ID.Desc()).Limit(1)).
	Sort(m.ID.Asc()).
	All(ctx)
```

Filter parents by the number of matching children. Load the same path explicitly when the response also needs those children.

```go
unhealthy, err := active.WhereHasAtLeast(down, 2).With(down).All(ctx)
```

Find monitors without any checks. A filtered path would test only the matching children.

```go
untested, err := monitors.WhereMissing(dashboard.Monitor{}.WithChecks()).All(ctx)
```

To show all checks for public monitors with a failure, reuse `active` and the `down` path. The relationship supplies the join keys. Only the parent filter uses `down`.

```go
public := active.Filter(m.Name.NotLike("internal-%"))
incidents, err := public.WhereHas(down).
	Sort(m.ID.Desc()).Limit(32).
	WithChecks().All(ctx)
```

Require a matching grandchild without loading the graph.

```go
annotated := down.WhereHas(dashboard.Check{}.WithNotes())
flagged, err := monitors.WhereHas(annotated).All(ctx)
```

</details>

### Subqueries and joins

Prefer `WhereHas` for a declared relationship. For independent queries on the same session, use a single-column membership subquery. The inner and outer columns must have compatible Go types.

```go
affected, err := active.
	Filter(m.ID.InQuery(failed, c.MonitorID)).
	All(ctx)
```

Use `Join` for complete models. Each failing check produces a pair with a monitor in `Left` and a check in `Right`. A monitor with two failures appears twice. Use `WithChecks` to get one monitor with a slice of checks.

```go
joined, err := active.Join(ctx, m.ID, failed, c.MonitorID)
```

When you only need the monitor name and check status, use `InnerJoinAs` to select those fields. The join keys can stay out of both results.

```go
type Service struct{ Name string }
type Failure struct{ Status string }
pairs, err := active.InnerJoinAs[Service, Failure](
	ctx, m.ID, failed, c.MonitorID,
)
```

Both join keys must belong to their source models and share an underlying value type. A null key never matches another row.

Keep unmatched parents with a left join. A nil child ID distinguishes an absent row from a nullable value on an existing row.

```go
type OptionalCheck struct {
	ID     *int64
	Status *string
}
allPairs, err := active.LeftJoinAs[Service, OptionalCheck](
	ctx, m.ID, failed, c.MonitorID,
)
```

### Select fields and values

Choose the result type with `Report[Card]()`. The database reads the columns that match the exported fields. Mark application-only fields with `db:"-"` to skip them. This query returns a `[]Card` containing just the IDs and names.

```go
type Card struct {
	ID   int64
	Name string
}
cards, err := active.Sort(m.ID.Asc()).Report[Card]().All(ctx)
```

For one card, call `active.Report[Card]().First(ctx)`. An empty result returns `sql.ErrNoRows` from `First` and an empty slice from `All`. A scan or callback error discards partial results. Use `active.All(ctx)` for full models and eager loads.

Uppercase each name and substitute zero for a missing owner. Each expression keeps its source field name.

```go
type Label struct {
	Name    string
	OwnerID int64
}
labels, err := active.Sort(m.ID.Asc()).Report[Label]().
	Field(m.Name.Upper()).
	OrDefault(m.OwnerID, 0).
	All(ctx)
```

The result contains `CHECKOUT` with owner 9 and `SEARCH` with owner 0. The stored values stay unchanged. To rename a field, pass its address as shown in the [projection guide](GUIDE.md#filter-and-sort-with-go-fields).

Read a single value from one matching row.

```go
name, err := m.Name.From(monitors.WhereID(1)).First(ctx)
```

Read one column from many rows. The column supplies the Go result type.

```go
statuses, err := c.Status.From(checks.Sort(c.ID.Asc())).All(ctx)
```

Get the distinct statuses for this set of checks.

```go
unique, err := c.Status.From(checks).Distinct(ctx)
```

### Aggregate and rank

For a single aggregate, choose the column and pass the filtered query to `From`. Use `Min` or `Max` for the lowest or highest value. A nil result means no non-null values contributed.

```go
lastID, err := c.ID.From(failed).Max(ctx)
```

Count distinct owners without transferring their IDs. `active.Count(ctx)` counts monitors, `dashboard.Monitors().OwnerID.From(active).Count(ctx)` counts assigned monitors, and `CountDistinct` counts different owners. Both column counts skip NULL.

```go
distinct, err := m.OwnerID.From(active).CountDistinct(ctx)
```

Use `Sum` or `Avg` on a numeric column. For example, `dashboard.Checks().ID.From(failed).Avg(ctx)` returns a `*float64`. For several aggregates in one statement, use a [grouped report](#defaults-and-concurrent-edits).

Reuse the `down` path from the [dashboard example](#combine-sibling-and-nested-loads) to count failed checks without loading any checks. The database selects `Name` and counts matching checks in one statement. `Failures` is the only field outside the monitor model and has the exact count type, `int64`. Search stays in the result with a count of zero.

```go
type Overview struct {
	Name     string
	Failures int64
}
overview, err := active.
	Sort(m.ID.Asc()).
	Report[Overview]().
	WithCount(down).
	All(ctx)
```

The ORM looks for `ChecksCount` first. If the report has two custom fields like `Failures` and `Successes`, bind each count to its destination. The addresses identify the fields. `All` returns a `[]Health` and leaves `h` untouched.

```go
type Health struct {
	Name                string
	Failures, Successes int64
}
up := dashboard.Monitor{}.WithChecks().Filter(c.Status.Eq("up"))
var h Health
health, err := active.Sort(m.ID.Asc()).Report(&h).
	WithCount(down, &h.Failures).
	WithCount(up, &h.Successes).
	All(ctx)
```

On MySQL, use a regular child table for two counts on the same path. MySQL rejects repeated references to a temporary table in one statement.

If the page only needs a yes or no answer, use an existence check instead of counting every failure.

```go
type Alert struct {
	Name         string
	ChecksExists bool
}
alerts, err := active.
	Sort(m.ID.Asc()).
	Report[Alert]().
	WithExists(down).
	All(ctx)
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

To get just the distinct pairs, use a report with one field per grouping key. Two failed checks on the same monitor produce a single row for that status.

```go
type MonitorStatus struct {
	MonitorID int64
	Status    string
}
distinctPairs, err := checks.
	Report[MonitorStatus]().
	GroupBy(c.MonitorID, c.Status).
	All(ctx)
```

Add the highest failing check ID to each count. The result type names the grouping key and the two measures.

```go
type FailureSummary struct {
	MonitorID int64
	Count     int64
	MaxID     int64
}
summaries, err := failed.Report[FailureSummary]().
	GroupBy(c.MonitorID).
	Count().
	Max(c.ID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	All(ctx)
```

`Count()` fills `Count`. For other measures, combine the operation and the mapped column name. For example, `Max(dashboard.Checks().ID)` fills `MaxID`. The ORM checks names and measure types before running the query. A missing or ambiguous field returns an error. Ties sort by the grouping keys in report order.

For [custom field names](GUIDE.md#combine-several-measures), bind aliases explicitly. The [report tests](integration/inferred_test.go) exercise both forms against the same data.

Get the largest matching check ID for each monitor. The relationship, operation and column give the result its name, `ChecksMaxID`. A monitor without failures has a nil `ChecksMaxID`. The same pattern works for `WithMin`, `WithSum` and `WithAvg`. Use a pointer to the child field type for sums and extrema, and `*float64` for averages. Sums and averages accept only numeric columns.

```go
type Latest struct {
	ID          int64
	ChecksMaxID *int64
}
lastFailures, err := active.
	Sort(m.ID.Asc()).
	Report[Latest]().
	WithMax(down, c.ID).
	All(ctx)
```

The generated path supplies the field name. If your bindings predate this feature, run `ormgen sync -native` with the matching generator, or use an explicit alias such as `Report(&h).WithCount(down, &h.Failures)`. The compiler checks that the child selector belongs to the path’s child type. The query checks the mapping and inferred output field before reading rows.

### Insert rows and children

The write examples start with empty tables and the same query bindings. The monitor name has a unique index. The [single insert](#write-in-a-transaction) writes its generated key back to the model.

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
check, err := monitors.InsertRelated(ctx, batch[0].ID,
	dashboard.Monitor{}.WithChecks(), dashboard.Check{Status: "down"})
```

Skip ID readback for an import that only needs success or failure.

```go
err = checks.InsertManyWithoutIDs(ctx, []dashboard.Check{
	{MonitorID: batch[0].ID, Status: "up"},
	{MonitorID: batch[1].ID, Status: "up"},
})
```

The ORM splits large writes at driver parameter limits. Hooks can require extra statements. On MySQL and MariaDB, `InsertMany` writes one row at a time when it cannot verify which generated ID belongs to each row. See [when the writer can batch inserts](GUIDE.md#mysql-batches-with-generated-ids) and the [batch tests](integration/conflict_batch_test.go).

### Update selected fields

Disable two monitors and clear their owners in one statement. An omitted selected field writes its Go zero value. Leave a field out of `Select` to keep its stored value.

```go
ids := []int64{batch[0].ID, batch[1].ID}
changed, err := monitors.WhereIDs(ids).
	Select(dashboard.Monitors().Enabled, dashboard.Monitors().OwnerID).
	Update(ctx, dashboard.Monitor{Enabled: false, OwnerID: nil})
```

Assign an owner by ID. `Set` takes the value directly, even though the model stores `OwnerID` as `*int64`. `UpdateOne` returns `sql.ErrNoRows` when the row is missing or hidden.

```go
err = monitors.UpdateOne(ctx, ids[0], dashboard.Monitors().OwnerID.Set(42))
```

To remove the owner, use `SetNull()`. It writes SQL NULL. `Set(0)` stores the number zero.

```go
err = monitors.UpdateOne(ctx, ids[0], dashboard.Monitors().OwnerID.SetNull())
```

Apply different changes to different keys in one transaction. A failure rolls back the batch.

```go
edited, err := monitors.UpdateEach(ctx,
	monitors.Edit(ids[0], dashboard.Monitors().Enabled.Set(true)),
	monitors.Edit(ids[1], dashboard.Monitors().LastStatus.Set("up")),
)
```

Use a complete record for [lifecycle callbacks](#when-hooks-run). `Save` inserts when a generated ID is unset. An existing key must match a visible row.

```go
current, err := monitors.ByID(ctx, ids[0])
if err == nil {
	current.LastStatus = "up"
	err = monitors.Save(ctx, &current)
}
```

For different values per key, use `UpdateEach`. For the same change across many keys, use `WhereIDs` and one `Update`. For a replacement and an increment in the same statement, [combine typed assignments](#defaults-and-concurrent-edits).

Filtered updates require a predicate. They return the driver's affected count. MySQL can report zero when a write leaves the value unchanged.

### Handle conflicts

The [example schema](dashboard/schema.sql) declares `monitors.name` unique. Check the unique constraint in your own schema before using that field as a conflict target.

Find a monitor by a unique name. Defaults apply only when creating the row.

```go
service, err := monitors.OnConflict(dashboard.Monitors().Name).FindOrCreate(ctx,
	dashboard.Monitor{Name: "Checkout", Enabled: false})
```

Ignore a duplicate on the named key and insert the missing monitor.

```go
incoming := []dashboard.Monitor{{Name: "Checkout"}, {Name: "Worker"}}
err = monitors.OnConflict(dashboard.Monitors().Name).InsertOrIgnore(ctx, incoming)
```

Replace only the named fields on a conflict. For a compound unique index, include every key column in index order.

```go
err = monitors.OnConflict(dashboard.Monitors().Name).
	Replace(dashboard.Monitors().Enabled, dashboard.Monitors().LastStatus).
	Upsert(ctx, incoming)
```

Read the stored row on the same writer before commit. The typed conflict target binds both the key and the replacement fields.

```go
saved, err := monitors.
	OnConflict(dashboard.Monitors().Name).
	Replace(dashboard.Monitors().Enabled).
	UpsertReturning(ctx, dashboard.Monitor{Name: "Worker", Enabled: true})
```

Bulk upserts skip per-record create hooks. See [competing indexes and concurrent writers](integration/contention_test.go) before relying on a particular statement count.

On a model without a soft-delete column, a filtered delete removes matching rows. Use `DeleteRecord` when per-record callbacks must run.

```go
removed, err := monitors.WhereID(saved.ID).Delete(ctx)
```

### Defaults and concurrent edits

These examples use the [catalog schema](integration/catalog/schema.sql). The session applies [tenant policy](integration/catalog_test.go) for tenant 1. The database supplies a default version of 1.

Ask the database to supply a default and return the stored value. Use `accounts.Defaults(catalog.Accounts().Version).Insert(ctx, &account)` when you only need the generated identity.

```go
accounts := db.Query[catalog.Account]()
account, err := accounts.Defaults(catalog.Accounts().Version).InsertReturning(ctx,
	catalog.Account{TenantID: 1, Name: "Operations"})
```

Increment a counter in the same statement as a replacement. Floating-point fields also accept fractional increments such as `reading.Temperature.Add(0.25)`. This avoids a read followed by a stale write.

```go
change := catalog.Accounts().Name.Set("Platform").And(catalog.Accounts().Version.Add(1))
changed, err := accounts.WhereID(account.ID).Update(ctx, change)
```

Require a known revision. A stale revision returns `orm.ErrConflict`. A successful edit increments the revision.

```go
err = accounts.AtVersion(catalog.Accounts().Version, 2).
	UpdateOne(ctx, account.ID, catalog.Accounts().Name.Set("Infra"))
```

For a single total, use the numeric column directly. `Sum` returns a pointer to the column's value type. `versions.Avg(ctx)` returns a `*float64`. Both return nil if every value is NULL or no row matches.

```go
versions := catalog.Accounts().Version.From(accounts)
total, err := versions.Sum(ctx)
```

For several aggregates in one statement, put the sum in `SumVersion` and the average in `AvgVersion`. Use a pointer or `sql.Null[T]` for a grouped measure that can return SQL NULL. The [catalog](integration/catalog) session exposes only the authorized tenant.

```go
type Versions struct {
	TenantID   int64
	SumVersion int64
	AvgVersion float64
}
a := catalog.Accounts()
stats, err := accounts.Report[Versions]().
	GroupBy(a.TenantID).
	Sum(a.Version).
	Avg(a.Version).
	All(ctx)
```

### Edit relationships and composite keys

Insert two tags with assigned string keys and attach both to the account.

```go
tags := db.Query[catalog.Tag]()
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
link, err := db.Query[catalog.Membership]().ByID(ctx, key)
```

Create a one-to-one child and load the inverse relationship alongside the tag collection.

```go
_, err = accounts.InsertRelated(ctx, account.ID,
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

### Reuse prepared statements

On MySQL and MariaDB, GoForj ORM can reuse a prepared statement when you repeat a parameterized model read on the same pool. The first read goes through the driver. Later reads bind fresh values. The ORM never caches rows.

Automatic reuse holds up to 16 statements per pool and 128 per process. Each connection can prepare its own copy. If your server limits prepared statements or your driver handles reuse, call `db = db.WithoutAutomaticStatementReuse()` before passing the session to your services. See [statement lifetimes](SESSIONS.md#reuse-statements-across-requests) for cleanup and transaction behavior.

To set your own capacity and control cleanup on any supported database, create an explicit cache at startup. Pass `cached` to your services and call `closeCache` at shutdown after requests finish.

```go
cached, closeCache := db.WithStatementCache(64)
defer closeCache()

row, err := cached.Query[catalog.Account]().ByID(ctx, account.ID)
```

This session keeps the first 64 combinations of SQL text and database pool. Additional queries run directly. Each pool can prepare a statement on multiple connections. Closing the cache leaves your pools and the original `db` open.

Measure with your driver and workload. Reuse helps most when the driver prepares the same statement on every call. Use a session without a cache for SQL that your driver cannot prepare.

### Transactions and locks

Transactions bypass the pool cache. To reuse statements inside a transaction, call `Prepared` on the transaction session. A nested transaction uses a savepoint. Return an error to roll back its work.

```go
err = db.Transaction(ctx, func(tx orm.DB) error {
	return tx.Prepared(4, func(session orm.DB) error {
		_, err := session.Query[catalog.Account]().ByID(ctx, account.ID)
		return err
	})
})
```

Roll back a trial edit while letting the outer transaction continue. Propagate unexpected errors to roll back the outer transaction too.

```go
discard := errors.New("discard trial edit")
err = db.Transaction(ctx, func(tx orm.DB) error {
	err := tx.Transaction(ctx, func(trial orm.DB) error {
		if err := trial.Query[catalog.Account]().
			UpdateOne(ctx, account.ID, catalog.Accounts().Name.Set("Trial")); err != nil {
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
	_, err = db.BindTx(tx).Query[catalog.Account]().ByID(ctx, account.ID)
	if err == nil {
		err = tx.Commit()
	}
}
```

On PostgreSQL or MySQL, acquire row locks in a writer transaction. Process the rows before the callback returns. SQLite rejects this query.

```go
err := db.Transaction(ctx, func(tx orm.DB) error {
	pending := tx.Query[dashboard.Monitor]().Filter(dashboard.Monitors().Enabled.Eq(true))
	rows, err := pending.Sort(dashboard.Monitors().ID.Asc()).ForUpdate().SkipLocked().Limit(8).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := pending.UpdateOne(ctx, row.ID, dashboard.Monitors().Enabled.Set(false)); err != nil {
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
latest, err := routed.Primary().Query[dashboard.Monitor]().ByID(ctx, 1)
```

## Write queries in SQL

A single `db.Query` call gives you typed methods whether you start with a model or a SQL file. [Run the examples](#generate-the-sql-methods) against a database with two accounts, Acme and Elm. Both have the gold tag. Only Acme has silver.

### Write a report without a model

Which tags reach the most accounts? Start with [analytics/dashboard.sql](integration/examples/analytics/dashboard.sql). Put `-- orm:queries` on the first line to opt in. The filename gives you `Dashboard` and the statement name gives you `ByTag`. Keep the marker off unrelated SQL files so they stay outside the report package.

```sql
-- orm:queries

-- name: ByTag :many
SELECT t.label, COUNT(a.id) AS accounts
FROM tags AS t
LEFT JOIN memberships AS m ON m.tag_id = t.id
LEFT JOIN accounts AS a ON a.id = m.account_id
    AND a.tenant_id = t.tenant_id
    AND a.deleted_at IS NULL
WHERE t.tenant_id = ?
GROUP BY t.label
ORDER BY accounts DESC, t.label;
```

The generated [DashboardQuery](integration/examples/analytics/queries_gen.go) exposes `ByTag` without record methods such as `Insert` or `Delete`. Each row in the returned `[]analytics.DashboardByTag` has a `Label string` and an `Accounts int64`.

```go
rows, err := db.Query[analytics.Dashboard]().ByTag(ctx, 7)
if err != nil {
	return err
}
for _, row := range rows {
	fmt.Println(row.Label, row.Accounts)
}
// gold 2
// silver 1
```

### Generate on save with GoForj

In a [GoForj v0.62.0](https://github.com/goforj/goforj/releases/tag/v0.62.0) Project with a managed database build, install [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) on your `PATH` and apply the migrations to the default development database. Start `forj dev` from the Project root. The CLI installs its pinned `ormgen` on first use.

Save the report above as `internal/analytics/dashboard.sql`. Before compiling, GoForj writes `internal/analytics/queries_gen.go`. Import the analytics package to call `db.Query[analytics.Dashboard]().ByTag(ctx, tenantID)`. For a model method, save [account.sql](#add-a-join-to-a-model) beside `account.go` instead.

If a statement fails, fix the SQL and save again. The last successful bindings stay in place. Restart `forj dev` after changing the schema outside the Project. Commit the SQL and generated Go files together so ordinary builds can use them without a database connection.

In a standalone Go module, [run ormgen directly](#generate-the-sql-methods). Use the explicit multi-driver command below when one report needs to run on several engines.

### Run one report on SQLite and MySQL

If you test on SQLite and deploy on MySQL, keep one copy of `dashboard.sql` in `internal/analytics`. Install `ormgen` v0.6.1 and [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1). Set `ORM_DATABASE_SQLITE` to your migrated SQLite file and `ORM_DATABASE_MYSQL` to your migrated MySQL DSN.

```sh
ormgen sync -native -driver sqlite,mysql -dir internal/analytics
```

Both databases use the same call.

```go
rows, err := db.Query[analytics.Dashboard]().ByTag(ctx, tenantID)
```

The generator checks the SQL against both schemas and writes one `queries_gen.go`. It rejects differences in field names, nullability, or incompatible types. A signed integer paired with an unsigned integer uses `int64`. Reading a value above `math.MaxInt64` returns an error.

Use a separate package for standalone reports. Model packages still use one driver. For PostgreSQL, include `postgres` in the driver list, set `ORM_DATABASE_POSTGRES`, and use `sqlc.arg(tenant_id)` in place of `?`.

### Add a join to a model

To list the accounts behind a count, put [account.sql](integration/examples/modelsql/account.sql) beside [account.go](integration/examples/modelsql/account.go). The matching model supplies the query type. Omit `-- orm:queries` when the filename matches a model.

```sql
-- name: Tagged :many
SELECT a.*
FROM accounts AS a
JOIN memberships AS m ON m.account_id = a.id
JOIN tags AS t ON t.id = m.tag_id AND t.tenant_id = a.tenant_id
WHERE a.tenant_id = ? AND t.label = ? AND a.deleted_at IS NULL
ORDER BY a.id;
```

The join selects every mapped account column in binding order. `Tagged` returns `[]modelsql.Account`, the same type as `accounts.All(ctx)`. Type `accounts.` in your editor to see `Tagged` beside `ByID` and `Filter`.

```go
accounts := db.Query[modelsql.Account]()
tagged, err := accounts.Tagged(ctx, 7, "gold")
if err != nil {
	return err
}
for _, account := range tagged {
	fmt.Println(account.Name)
}
// Acme
// Elm
```

### Return a custom result

Add a second statement to the same `account.sql`. The left joins keep accounts with no tags in the result.

```sql
-- name: Summary :one
SELECT a.id, a.name, COUNT(t.id) AS tag_count
FROM accounts AS a
LEFT JOIN memberships AS m ON m.account_id = a.id
LEFT JOIN tags AS t ON t.id = m.tag_id AND t.tenant_id = a.tenant_id
WHERE a.id = ? AND a.tenant_id = ? AND a.deleted_at IS NULL
GROUP BY a.id, a.name;
```

The selected columns and their aliases determine the fields on the [generated result](integration/examples/modelsql/queries_gen.go).

```go
type AccountSummary struct {
	ID       int64
	Name     string
	TagCount int64
}
```

Both IDs are integers. The generator uses a parameter struct when two inputs share a Go type, so you can see which value identifies the tenant. It also generates a parameter struct for any query with more than two inputs. A `:one` query returns `sql.ErrNoRows` when nothing matches.

```go
account, err := accounts.ByID(ctx, 1)
if err != nil {
	return err
}
summary, err := accounts.Summary(ctx, modelsql.AccountSummaryParams{
	ID:       account.ID,
	TenantID: account.TenantID,
})
if err != nil {
	return err
}
fmt.Println(summary.Name, "has", summary.TagCount, "tags")
// Acme has 2 tags
```

### Return both sides of a join

Use `sqlc.embed` when the caller needs complete records from two tables. The [generated consumer test](cmd/ormgen/named_sql_app_test.go) creates a person with a team and one without a team. It uses this statement from [person.sql](cmd/ormgen/testdata/namedsql/person.sql). The test replaces the `fixture_` table prefix to isolate each run.

```sql
-- name: Details :many
SELECT sqlc.embed(p), sqlc.embed(t)
FROM fixture_people p
LEFT JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;
```

`people.Details(ctx)` returns a slice of `PersonDetails`. Each item has a `Person` and a `*Team`. Check `item.Team != nil` before reading its title. The test also checks the team's JSON labels and the person's custom field codec.

Both models must live in the query package. Each expanded column must match the model's scan order. For a smaller result, select the columns you need and give duplicate names distinct aliases. Nullable scalar columns become pointers.

### Rank rows in SQL

The [dashboard report](cmd/ormgen/testdata/namedsql/dashboard.sql) uses a common table expression and a window function. The cast lets sqlc infer the rank type. This is the SQLite and PostgreSQL version. MySQL and MariaDB use `SIGNED` in the cast.

```sql
-- name: Ranked :many
WITH ranked AS (
    SELECT id, CAST(ROW_NUMBER() OVER (ORDER BY id DESC) AS INTEGER) AS pos
    FROM fixture_people
)
SELECT id, pos FROM ranked ORDER BY pos;
```

Call `db.Query[Dashboard]().Ranked(ctx)` from the same package. The ORM routes statements starting with `WITH` to the writer because a CTE can change rows.

### Update rows with named parameters

Use `sqlc.arg` to name each input. Here the tenant and soft-delete predicates limit the update in [account.sql](integration/examples/modelsql/account.sql).

```sql
-- name: Rename :execrows
UPDATE accounts SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
    AND deleted_at IS NULL;
```

```go
changed, err := accounts.Rename(ctx, modelsql.AccountRenameParams{
	ID:       account.ID,
	TenantID: account.TenantID,
	Name:     "Acme Studio",
})
if err != nil {
	return err
}
fmt.Println(changed, "account renamed")
// 1 account renamed
```

| Annotation | Generated return values |
| --- | --- |
| `:one` | A row and an error. An empty result returns `sql.ErrNoRows`. |
| `:many` | A slice and an error. |
| `:exec` | An error. |
| `:execrows` | The driver's affected row count and an error. |

Use `:one` or `:many` with `RETURNING` on databases that support the statement. See the [SQLite version update](integration/examples/modelsql/account.sql) and [rollback checks](integration/model_sql_test.go).

For transformed values, use direct column assignments and select the original columns. The generator uses field rules when sqlc identifies the source column and the model is in the same package. [ChangePayload](cmd/ormgen/testdata/namedsql/person.sql) accepts a Go slice, runs the model codec, compresses the result, and encrypts it. The [consumer test](cmd/ormgen/testdata/namedsql/app_test.go) checks the stored bytes and rolls back a second change.

SQL literals, computed expressions, and reports in a separate package work with the stored representation. Keep transformed fields out of predicates and sort keys. Named mutations do not invoke record save hooks.

### Read a write before commit

Use the callback's `tx` for both calls. The SQL summary sees the new row before commit. Returning an error rolls back the insert. The [rollback test](integration/model_sql_test.go) checks the database after the callback returns.

```go
return db.Transaction(ctx, func(tx orm.DB) error {
	accounts := tx.Query[modelsql.Account]()
	account := modelsql.Account{TenantID: 7, Name: "New account"}
	if err := accounts.Insert(ctx, &account); err != nil {
		return err
	}
	summary, err := accounts.Summary(ctx, modelsql.AccountSummaryParams{
		ID:       account.ID,
		TenantID: account.TenantID,
	})
	if err != nil {
		return err
	}
	fmt.Println(summary.Name, "has", summary.TagCount, "tags")
	// New account has 0 tags
	return nil
})
```

### Generate the SQL methods

Run the [executable walkthrough](integration/named_sql_example_test.go) from this checkout with Go 1.27 or newer. The generated Go files are checked in, so running the example needs no sqlc installation.

```sh
go -C integration test -run '^Example_namedSQL$' -count=1 .
```

To edit the queries, install the `sqlite3` CLI and [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) on your `PATH`. Run these commands from the repository root in a POSIX shell. They build this branch's generator and load the example schema into a temporary database.

```sh
(
	set -e
	work=$(mktemp -d)
	trap 'rm -f "$work/app.db" "$work/ormgen" && rmdir "$work"' EXIT
	export ORM_DATABASE="$work/app.db"
	sqlite3 "$ORM_DATABASE" < integration/catalog/schema.sql
	go -C cmd/ormgen build -o "$work/ormgen" .
	"$work/ormgen" sync -native -dir integration/examples
	"$work/ormgen" sync -native -dir integration/examples -check
)
```

`ormgen` reads the schema and asks sqlc to analyze the queries. You maintain the SQL and commit each package's `queries_gen.go`. You don't need a separate `sqlc.yaml` or a second client. Use `-check` in CI to catch stale methods.

**The SQL owns the predicates.** Include tenant and soft-delete conditions in the statement. Start from a fresh query because named SQL rejects builder state such as `Filter`, `Sort`, and `Limit`. Sessions with policies, table routing, resolvers, or shards return `orm.ErrScope`.

Generate against the database your app uses. Set `ORM_DATABASE` to the migrated database and choose `-driver sqlite`, `-driver postgres`, or `-driver mysql` (also for MariaDB). Use the current PostgreSQL schema or the selected MySQL database. Generated methods reject drivers outside the selected list. Use `sqlc.arg` or your engine's own placeholders. The generator does not translate SQL between dialects.

Attach SQL methods to a model with a primary key or use a SQL-only group. Use a cast when sqlc cannot infer a supported Go type. Generated SQL methods do not support arrays or expanding slice parameters.

For a one-off query, use [RawAs](#use-explicit-sql). If you already generate a separate sqlc client, [share its transaction](SESSIONS.md#share-a-transaction-with-sqlc).

### Use explicit SQL

For a query you only need once, pass SQL directly to `RawAs`. This path works with the released runtime and needs no generator.

Which check last failed for each monitor? Use a window function to rank failures in SQL. Give the columns names that match your Go fields and pass the status separately.

```go
type Failure struct {
	MonitorID int64
	CheckID   int64
}

const query = `WITH ranked AS (
    SELECT monitor_id, id AS check_id,
           ROW_NUMBER() OVER (PARTITION BY monitor_id ORDER BY id DESC) AS pos
    FROM checks
    WHERE status = ?
)
SELECT monitor_id, check_id FROM ranked WHERE pos = 1 ORDER BY monitor_id`

failures, err := db.RawAs[Failure](ctx, query, "down")
```

`RawAs` returns `[]Failure`. It matches `check_id` to `CheckID` by name, so reordering the SELECT list leaves the result intact. Each column must match exactly one exported field and vice versa, even for an empty result. Use distinct aliases for duplicate names, `db:"-"` for local fields and pointers or `sql.Null[T]` for nullable values.

This SQLite example uses `?` placeholders. Use `$1`, `$2` and so on with PostgreSQL. For a streaming callback, use [`Raw`](https://pkg.go.dev/goforj.dev/orm#DB.Raw).

Inside a transaction, `tx.Raw` and `tx.RawAs` now reuse the transaction directly. Return query and scan errors from the transaction callback so the ORM rolls back the work. If you use `BindTx`, roll back the underlying `*sql.Tx` yourself on error.

If you previously caught an error and continued, wrap the call in a nested `tx.Transaction` and return the error from that callback. The nested transaction creates a savepoint so the outer transaction can continue. Standalone calls still run in their own transaction. The ORM also keeps a savepoint around calls with `Before` or `After` hooks inside a transaction.

Both methods require an unscoped writer and reject policies, table routing, resolvers and shard sessions. Keep tenant filters in the SQL.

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

Count distinct monitor and status pairs in one statement. The outer count avoids loading each pair into Go.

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

## Troubleshooting

### Handle query errors

Use `errors.Is(err, sql.ErrNoRows)` to recognize a missing result even when the error is wrapped. A filter, tenant policy, or soft delete can hide an existing row. Use `Exists` if you only need a yes or no.

| Result | What to check |
| --- | --- |
| `sql.ErrNoRows` from `ByID` or `First` | No visible row matched. Use `All` for a list where zero matches is a normal result. |
| `orm.ErrConflict` | The expected revision is no longer visible. [Reload the record](#defaults-and-concurrent-edits) before deciding whether to apply the change again. |
| `orm.ErrScope` | The operation violates a [visibility rule](SESSIONS.md#enforce-visibility). Check the session, tenant, and values supplied by the application. |
| `orm.ErrTxBusy` | Operations overlap on one transaction handle. Use the innermost callback's `tx` and finish each operation before starting another. |
| `orm.ErrRecursion` | A [hook](#when-hooks-run) reentered its own operation on the same table. Check which query the hook calls. |

For duplicate keys, foreign keys, and lock failures, the optional [dberrors module](plugins/dberrors/errors.go) classifies supported driver errors. It leaves retry decisions to your application.

### See which SQL ran

Use `Inspect(ctx)` to [preview the root statement](#combine-predicates) and count its arguments. To see the queries that actually run, add `Debug()` to the [quick start](#quick-start) query.

```go
monitors, err := active.Debug().WithChecks().All(ctx)
```

With no logger configured, this call logs to standard error. The original `active` query stays quiet. Look for a monitor query followed by a batched check query when monitors match.

For application-wide logging, [configure a logger](SESSIONS.md#log-sql-statements) with `ShowCaller` to include the file and line number. The example below shows a successful statement, a slow statement, and an error. Bound arguments are hidden by default. SQL literals remain visible.

![SQL logs with duration, row count, and caller location](docs/assets/query-logging.svg)

### Diagnose common surprises

| Symptom | Next step |
| --- | --- |
| A model has no `Query` method or a selector is missing | Check the literal `TableName()` method and `//orm:columns` directive. [Preview sync](#preview-and-apply-the-changes) against the migrated database. |
| SQLite reports a missing table after you created it | Verify the database path. With `:memory:`, each connection has its own database. The [example](integration/examples/quickstart/main.go) uses `pool.SetMaxOpenConns(1)`. |
| A write rejects a query that works for reads | Start with a fresh query. For a set update or delete, add a predicate. To change a page, select the IDs first and use `WhereIDs` without sorting, pagination, or eager loads. |
| A partial update skips model validation | [Check the callback scope](SESSIONS.md#choose-callback-scope). Use `Save` with a complete record if the rule depends on record hooks. |
| An encoded field fails after deployment | Check the [field declaration](#field-storage), generated bindings, configured providers, and stored format. Existing rows need a compatible decoder or a data migration. |

## Measure query cost

Use `Inspect` to check the root statement. Count relationship queries separately. For a nonempty page, `WithChecks()` batches the child lookup across parents. Large key sets can require several batches. Use `WhereHas` for a parent filter, a count projection for a number, and `With` for the child records themselves.

Run the [side-by-side checks](benchmarks/shapes_test.go) and [report benchmarks](benchmarks/report_test.go) on SQLite. The first command compares returned values. The second records elapsed time, bytes, and allocations for a 32-group report and a 32-row update.

```sh
go -C benchmarks test -run 'TestQueryShapes|TestQuerySemantics|TestWindowReport' -count=1 .
go -C benchmarks test -run '^$' -bench '^Benchmark(GroupedReport|SelectedUpdate)$' -benchmem -count=6 .
```

The report benchmark compares raw SQL, GORM, a narrow GoForj projection, and a GoForj model key. The update benchmark compares GoForj and GORM. Use [the benchmark guide](benchmarks/README.md) to separate client overhead from server execution. Fewer allocations can still come with similar or higher execution time.

## Use an existing database stack

- [Share a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc) with `db.BindTx(tx)` and `queries.WithTx(tx)` so a report can read uncommitted changes.
- [Migrate one GORM operation](SESSIONS.md#migrate-one-gorm-operation) on the same pool or transaction. The [compatibility module](gorm/README.md) accepts a `*gorm.DB`.
- [Route tenant requests](SESSIONS.md#route-before-querying) to a database and [scope visible rows](SESSIONS.md#enforce-visibility) within it.
- [Log SQL statements](SESSIONS.md#log-sql-statements) with `Debug()` or a session logger.
- [Trace operations and collect metrics](SESSIONS.md#add-telemetry) with optional OpenTelemetry and Prometheus modules.

## Performance

[All 19 workloads](benchmarks/isolated/RESULTS.md) · [Raw samples](benchmarks/isolated/samples.csv) · [Benchmark guide](benchmarks/README.md)

How much time does the Go client spend building a query and reading rows? A [fixed driver](benchmarks/isolated/driver_test.go) returns the same data to handwritten `database/sql`, GORM and GoForj ORM. These numbers exclude network latency, query planning and disk I/O.

| Client work | database/sql | GORM | GoForj ORM | Allocations per op, GORM / GoForj |
|---|---:|---:|---:|---:|
| Look up one record | 690 ns | 2.38 µs | 1.06 µs | 52 / 13 |
| Read 100 rows | 11.85 µs | 47.45 µs | 13.23 µs | 634 / 21 |
| Read 1,000 rows | 91.74 µs | 412.62 µs | 98.30 µs | 6,039.5 / 25 |
| Load 8 parents with 4 children each | 5.83 µs | 27.74 µs | 6.34 µs | 431 / 35 |
| Dispatch an update | 130 ns | 1.80 µs | 532 ns | 44 / 8 |

Medians from 12 samples per workload on an Apple M4 Max with Go 1.27.5, four Go CPUs, GORM v1.31.2 and GoForj ORM v0.11.3. The full report includes v0.11.2 for comparison. Run `make bench` and open the printed URL for a local browser report.

**What changes with a real database?** [Compare time, throughput and allocations](https://goforj.dev/performance#bench-database) for GoForj ORM, GORM, Laravel Go, Bun, Ent and handwritten SQL on PostgreSQL, MySQL, MariaDB and SQLite.

The [earlier three-database report](RESULTS.md) also covers bulk inserts. In that earlier run, GoForj had lower median latency than GORM in 25 of 30 cases. GORM was faster for 32-row bulk inserts on all three engines. That run predates changes to generated key readback. [Compare inserts with and without generated IDs](benchmarks/README.md#compare-batch-inserts) before choosing a write path.

## Development

Run the example and repository checks from the checkout with Go 1.27 or newer.

```sh
make example
make vet test-race
make check-generated
```

See the [module guide](MODULES.md) for optional dependencies and database tests.
