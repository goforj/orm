<p align="center">
  <img src="https://raw.githubusercontent.com/goforj/orm/main/docs/assets/logo.png" width="300" alt="GoForj ORM">
</p>

<p align="center">
  Query the same models with typed Go or handwritten SQL. Keep your <code>*sql.DB</code>.
</p>

<p align="center">
  <a href="https://pkg.go.dev/goforj.dev/orm"><img src="https://pkg.go.dev/badge/goforj.dev/orm.svg" alt="Go Reference"></a>
  <a href="https://github.com/goforj/orm/releases/tag/v0.14.1"><img src="https://img.shields.io/badge/version-v0.14.1-blue" alt="Version v0.14.1"></a>
</p>

<p align="center">
  <a href="#installation">First app</a> ·
  <a href="#use-your-own-database">Existing database</a> ·
  <a href="#write-queries-in-sql">SQL</a> ·
  <a href="#examples">Examples</a> ·
  <a href="#testing">Testing</a> ·
  <a href="#performance">Benchmarks</a> ·
  <a href="#reference">Reference</a>
</p>

<a name="start-with-the-model"></a>

## Quick Start

Which enabled monitors have failed at least one check? In Go, `WhereHas` finds them without loading their check history.

```go
q := db.Query[dashboard.Monitor]()
m := dashboard.Monitors()
c := dashboard.Checks()

down := dashboard.Monitor{}.
	WithChecks().
	Filter(c.Status.Eq("down"))

rows, err := q.
	Filter(m.Enabled.Eq(true)).
	WhereHas(down).
	Sort(m.Name.Asc()).
	All(ctx)
```

Prefer SQL? [Write the join in `monitors.sql`](#write-queries-in-sql). The generator adds `ByCheckStatus` to the same query type.

```go
q := db.Query[dashboard.Monitor]()
rows, err := q.
	ByCheckStatus("down").
	All(ctx)
```

Both queries return `[]dashboard.Monitor`. In the sample data, Checkout appears once even though two of its checks failed.

[Build the app from scratch](#installation) · [Use your existing tables](#use-your-own-database) · [Run the repository demo](#run-the-example)

<a name="generate-a-model-package"></a>

## Installation

Start in an empty directory with Go 1.27 or newer, the `sqlite3` command, and a POSIX shell. Install the ORM, a SQLite driver, and the `ormgen` code generator.

```bash
go mod init example.com/app
go get goforj.dev/orm@v0.14.1
go get goforj.dev/sqlite@v1.0.1
go install goforj.dev/orm/cmd/ormgen@v0.7.0
```

Make sure your Go binary directory is on `PATH`. It defaults to `$(go env GOPATH)/bin`. You only need sqlc for [handwritten SQL](#write-queries-in-sql).

### Create the Tables

Save this as `schema.sql` next to `go.mod`. Checkout has two failed checks, Search has one successful check, and Worker is disabled.

```sql
CREATE TABLE monitors (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_status TEXT NOT NULL DEFAULT '',
    owner_id INTEGER
);
CREATE TABLE checks (
    id INTEGER PRIMARY KEY,
    monitor_id INTEGER NOT NULL
        REFERENCES monitors(id),
    status TEXT NOT NULL
);

INSERT INTO monitors VALUES
    (1, 'Checkout', TRUE, 'down', 9),
    (2, 'Search', TRUE, 'up', NULL),
    (3, 'Worker', FALSE, 'idle', NULL);
INSERT INTO checks VALUES
    (1, 1, 'up'), (2, 1, 'down'),
    (3, 1, 'down'), (4, 2, 'up');
```

Create the database once. Keep this shell open so the generator and your program read the same file.

```bash
export ORM_DATABASE="$PWD/uptime.db"
sqlite3 "$ORM_DATABASE" < schema.sql
```

### Generate the Models

`make:model` creates a Go struct for each table. `sync` generates the query methods.

```bash
ormgen make:model -dir dashboard -table monitors
ormgen make:model -dir dashboard -table checks
ormgen sync -native -dir dashboard
```

Open `dashboard/monitor.go`. The foreign key on `checks.monitor_id` gives `Monitor` a `Checks []Check` field. The generator writes `Monitors()` and `WithChecks()` to `dashboard/queries_gen.go`.

### Run Your First Query

Save this as `main.go` alongside `schema.sql`. The program opens the same database that `ormgen` inspected.

```go
// Command uptime lists enabled monitors that have failed a check.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"

	"example.com/app/dashboard"
	"goforj.dev/orm"
	"goforj.dev/sqlite"
)

// main reports errors after the pool closes.
func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

// run enables foreign keys on every SQLite connection.
func run(ctx context.Context) error {
	dsn := os.Getenv("ORM_DATABASE") + "?_pragma=foreign_keys(1)"
	pool, err := sql.Open(sqlite.DriverName, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})

	q := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()
	c := dashboard.Checks()

	down := dashboard.Monitor{}.
		WithChecks().
		Filter(c.Status.Eq("down"))

	rows, err := q.
		Filter(m.Enabled.Eq(true)).
		WhereHas(down).
		Sort(m.Name.Asc()).
		All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Println(row.Name)
	}
	return nil
}
```

Run the program in the same directory.

```bash
go mod tidy
go run .
# Checkout
```

Try `c.Status.Eq("up")` instead. Both Checkout and Search have passed a check, so the program prints both names. Go catches mistakes like `m.Enabled.Eq("yes")` at compile time because `Enabled` is a `bool`.

<a name="add-the-join-in-accountssql"></a>

## Write Queries in SQL

Use the same `Monitor` model and the same loop that prints the names. Only the query changes.

Install [sqlc](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) and check that your shell can find it. `ormgen sync` runs it by name.

```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
sqlc version
# v1.31.1
```

Save this join as `dashboard/monitors.sql` beside `monitor.go`. The filename matches the table.

```sql
-- name: ByCheckStatus :many
SELECT DISTINCT m.*
FROM monitors AS m
JOIN checks AS c ON c.monitor_id = m.id
WHERE m.enabled = TRUE AND c.status = ?
ORDER BY m.name;
```

`ByCheckStatus` names the method. `:many` allows multiple rows. `m.*` selects the mapped monitor columns, and `DISTINCT` keeps Checkout from appearing twice.

Regenerate the methods. In CI, use `-check` to detect stale files without changing them.

```bash
ormgen sync -native -dir dashboard
ormgen sync -native -dir dashboard -check
```

In `main.go`, replace the lines from `q := db.Query[dashboard.Monitor]()` through `All(ctx)`. Keep the error check and print loop.

```go
q := db.Query[dashboard.Monitor]()
rows, err := q.
	ByCheckStatus("down").
	All(ctx)
```

Run the program again. Only Checkout matches.

```bash
go run .
# Checkout
```

Start from a fresh query. Include tenant checks, soft-delete conditions, sorting, and limits in the SQL. Calling `Filter` before `ByCheckStatus` returns an error when you run it. Sessions with policies, table routing, resolvers, or shards return `orm.ErrScope`.

| SQL with ormgen v0.7.0 | How to run it |
| :--- | :--- |
| Model `SELECT :many` | Call `All(ctx)` for a list or `First(ctx)` for one match. |
| Model `SELECT :one` | Call `First(ctx)`. |
| Write, statement starting with `WITH`, or standalone report | Pass `ctx` first. The method runs immediately. |

`First(ctx)` stops scanning after one row. To limit what the database returns, include `LIMIT 1` in your SQL.

## Use Your Own Database

Keep your current driver. The ORM core uses only the Go standard library. With Go 1.27 or newer, install the runtime and generator from your module root.

```bash
go get goforj.dev/orm@v0.14.1
go install goforj.dev/orm/cmd/ormgen@v0.7.0
```

Pass your existing `*sql.DB` to `orm.Open`. Your application closes the pool at shutdown.

```go
db := orm.Open(pool, orm.Config{
	Dialect: orm.SQLite,
})
```

Point `ORM_DATABASE` at your migrated development database. Use a file path for SQLite or a connection string for a server. Match the dialect in `orm.Open` to the driver you pass to `make:model` and `sync`.

| Database | Generator flag | Runtime dialect |
| :--- | :--- | :--- |
| SQLite | `-driver sqlite` (default) | `orm.SQLite` |
| PostgreSQL | `-driver postgres` | `orm.Postgres` |
| MySQL or MariaDB | `-driver mysql` | `orm.MySQL` |

Already have a struct? Skip `make:model`. Add `//orm:columns` above the struct and return a string literal from `TableName()`. The [monitor model](#define-the-monitor-model) shows both.

For a PostgreSQL `accounts` table, generate the model and preview the query methods with `-diff` before writing them.

```bash
export ORM_DATABASE="postgres://localhost/app_dev"
ormgen make:model -driver postgres -dir models -table accounts
ormgen sync -native -driver postgres -dir models -diff
ormgen sync -native -driver postgres -dir models
```

For SQLite, set `ORM_DATABASE` to a path such as `"$PWD/dev.db"` and omit `-driver postgres` from each command.

After a migration, update the Go fields you want to map and run `sync` again. Keep your methods outside the generated relationship markers. Commit the models, any SQL files, and `queries_gen.go` together so builds can run without a database.

GoForj v0.64.0 [manages an older generator](docs/sql.md#generate-on-save-with-goforj). It reads `monitor.sql` and uses `q.ByCheckStatus(ctx, "down")`. If you already use named SQL, [check how SELECT calls change](GUIDE.md#regenerate-model-sql) before regenerating.

## Examples

| Task | Examples |
| :--- | :--- |
| Read | [Find by ID](#find-and-filter) · [Combine filters](#combine-filters) · [Select values and count rows](#select-values-and-count-rows) · [Inspect SQL](#inspect-the-sql) |
| Page | [Offset and total](#page-through-results) · [Cursor](#continue-from-a-cursor) · [Batches](#process-rows-in-batches) |
| Relationships | [Load checks](#load-related-checks) · [Count checks](#count-checks-instead) · [Find missing checks](#find-monitors-without-checks) · [Define relationships](#define-the-monitor-model) · [Load nested notes](#load-nested-notes) · [Join and rank](#join-checks-and-rank-monitors) |
| Write | [Insert](#create-a-monitor) · [Update](#update-one-field) · [Batch insert](#insert-several-monitors) · [Transaction](#record-a-check-in-a-transaction) · [Upsert](#upsert-by-name) · [Delete](#delete-by-id) |

The read examples use the [sample data](#create-the-tables). Checks appear oldest first.

| ID | Name | Enabled | Checks |
| --- | --- | --- | --- |
| 1 | Checkout | Yes | up, down, down |
| 2 | Search | Yes | up |
| 3 | Worker | No | None |

### Find and Filter

The read examples share `db` and `ctx` from [your first query](#run-your-first-query). In a new function, keep the bindings your example uses and check `err` before using each result.

```go
m := dashboard.Monitors()
c := dashboard.Checks()

monitors := db.Query[dashboard.Monitor]()
checks := db.Query[dashboard.Check]()
active := monitors.Filter(m.Enabled.Eq(true))
failed := checks.Filter(c.Status.Eq("down"))
```

Use `m` and `c` for typed column names. Calling `dashboard.Monitors()` copies the bindings without allocating or opening a connection. Filtering `monitors` leaves it unchanged, so you can still query disabled rows.

Look up Checkout by ID. Change `1` to `3` to try the missing-row case. Worker exists, but the `active` filter hides it. Use the standard `errors` package to check for `sql.ErrNoRows`.

```go
checkout, err := active.ByID(ctx, 1)
if errors.Is(err, sql.ErrNoRows) {
	fmt.Println("Monitor unavailable")
	return nil
}
if err != nil {
	return err
}
```

Use Checkout's ID to see whether it has ever failed.

```go
found, err := failed.
	Filter(c.MonitorID.Eq(checkout.ID)).
	Exists(ctx)
```

`found` is `true`. The database checks for a match without sending the check history back to Go.

For the latest failed check, sort by descending ID before calling `First`.

```go
latest, err := failed.Sort(c.ID.Desc()).First(ctx)
```

To load several monitors, pass their IDs together. If no rows match, `All` returns an empty result without an error.

```go
ids := []int64{1, 2}
rows, err := monitors.
	WhereIDs(ids).
	Sort(m.Name.Asc()).
	All(ctx)
```

### Combine Filters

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

### Select Values and Count Rows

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

### Inspect the SQL

Use `Inspect` to see the statement and argument count without running the query.

```go
statement, arguments, err := active.
	Filter(m.ID.NotIn(2, 3)).
	Inspect(ctx)
```

`statement` contains placeholders. `arguments` counts the three bound values, one for `Enabled` and two for the excluded IDs.

To see which statements actually run, add `Debug()` to one query. With the default logger, both lookups appear on standard error.

```go
logged, err := active.Debug().
	WithChecks().
	All(ctx)
```

The original `active` query stays quiet. The default logger hides bound values. SQL literals remain visible.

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

### Continue from a Cursor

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

### Process Rows in Batches

Read the three monitors two rows at a time. `Batches` closes each page before calling your function, so the callback can use the same pool.

```go
processed := 0
err = monitors.Batches(ctx, 2, func(batch []dashboard.Monitor) error {
	processed += len(batch)
	return nil
})
```

`processed` is 3. For one row at a time, use `Each`. It keeps a connection open while the callback runs.

### Load Related Checks

Load up to 50 enabled monitors and their checks, starting with the highest monitor ID.

```go
recent, err := active.
	Sort(m.ID.Desc()).
	Limit(50).
	WithChecks().
	All(ctx)
```

`WithChecks()` fetches the checks in a second query for this page. A monitor with 100 checks takes one slot on the page.

To load only the latest failure **per monitor**, apply `Limit(1)` to the checks.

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

<a name="summarize-the-same-page"></a>

### Count Checks Instead

For totals, reuse the [enabled monitors query](#find-and-filter) and return a plain Go struct. `Summary` needs no tags or generated code.

```go
type Summary struct {
	Name   string
	Checks int64
}

checkHistory := dashboard.Monitor{}.
	WithChecks()
summaries, err := active.
	Sort(m.ID.Asc()).
	Report[Summary]().
	WithCount(checkHistory).
	All(ctx)
```

One query returns a `[]Summary` with two rows. Checkout has three checks and Search has one.

### Find Monitors without Checks

Find Worker by looking for an empty check history. Start with `monitors` to include disabled rows.

```go
history := dashboard.Monitor{}.WithChecks()
untested, err := monitors.
	WhereMissing(history).
	All(ctx)
```

### Define the Monitor Model

The [SQLite example](#generate-the-models) gets `Checks` from a foreign key. To attach notes to either a monitor or a check, store the owner's type alongside its ID.

From your example module, add the notes table and generate its model.

```bash
sqlite3 "$ORM_DATABASE" <<'SQL'
CREATE TABLE notes (
    id INTEGER PRIMARY KEY,
    owner_id INTEGER NOT NULL,
    owner_kind TEXT NOT NULL,
    body TEXT NOT NULL
);
INSERT INTO notes VALUES
    (1, 3, 'check', 'timeout'),
    (2, 1, 'monitor', 'primary');
SQL
ormgen make:model -dir dashboard -table notes
```

Save this file as `dashboard/relationships.go`. `MorphMany` matches both `owner_id` and `owner_kind`, so a monitor and a check can share an ID without sharing notes.

```go
// Package dashboard shares one notes table across monitors and checks.
package dashboard

import "goforj.dev/orm"

// Relationships selects notes owned by a monitor.
func (Monitor) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}

// Relationships selects notes owned by a check.
func (Check) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}
```

Run `ormgen sync -native -dir dashboard` again. In `dashboard/monitor.go`, the generator adds `Notes` alongside `Checks`.

```go
// Monitor maps one row of monitors.
//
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

// TableName identifies the database table for generation.
func (Monitor) TableName() string { return "monitors" }
```

### Load Nested Notes

After [adding the notes table](#define-the-monitor-model), load notes on [Checkout](#find-and-filter) and on its checks in the same call.

```go
checkNotes := dashboard.Check{}.WithNotes()
graph, err := monitors.
	WithNotes().
	WithChecks(checkNotes).
	ByID(ctx, checkout.ID)
```

Checkout's note says `"primary"`. Check 3 has the note `"timeout"`.

### Join Checks and Rank Monitors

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

### Create a Monitor

The write examples change the sample data. Start with `ctx` and `db` in a new function. Pass a pointer so `Insert` can set `monitor.ID`.

```go
monitors := db.Query[dashboard.Monitor]()
monitor := dashboard.Monitor{
	Name:    "Billing",
	Enabled: true,
}
err := monitors.Insert(ctx, &monitor)
```

### Update One Field

After checking the insert error, disable Billing by ID.

```go
m := dashboard.Monitors()
err = monitors.UpdateOne(
	ctx, monitor.ID, m.Enabled.Set(false),
)
```

`Set(false)` leaves the name and last status intact. If no visible row matches, `UpdateOne` returns `sql.ErrNoRows`. Use `Save` with a complete record when you need model callbacks.

### Insert Several Monitors

Reuse `monitors` and `err` from [the single insert](#create-a-monitor). After `InsertMany` succeeds, each element has its generated ID.

```go
batch := []dashboard.Monitor{
	{Name: "API", Enabled: true},
	{Name: "Docs", Enabled: true},
}
err = monitors.InsertMany(ctx, batch)
```

### Record a Check in a Transaction

Add `RecordCheck` to the `dashboard` package with imports for `context` and `goforj.dev/orm`. Both writes use `tx`. Returning an error rolls back the transaction.

```go
// RecordCheck saves a check and its monitor status together.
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

Call `dashboard.RecordCheck(ctx, db, 1, "up")` to record a successful check for Checkout. Both changes commit together.

### Upsert by Name

Use the [unique constraint on `name`](#create-the-tables) to insert Worker if it is missing. If Worker exists, update only `Enabled`.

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

### Delete by ID

After checking `err` from the [upsert](#upsert-by-name), delete the saved row by its ID. This model has no soft-delete column, so the delete is permanent.

```go
removed, err := monitors.
	WhereID(saved.ID).
	Delete(ctx)
```

`Delete` requires a predicate. To run record callbacks, use `DeleteRecord` with a complete model. Models with an `orm.DeletedAt` field support soft deletes and restores.

## Testing

Save this as `monitor_test.go` next to `main.go` and [`schema.sql`](#create-the-tables). The test starts with a fresh in-memory database, so your `uptime.db` file stays untouched.

```go
package main

import (
	"database/sql"
	_ "embed"
	"testing"

	"example.com/app/dashboard"
	"goforj.dev/orm"
	"goforj.dev/orm/ormtest"
	"goforj.dev/sqlite"
)

//go:embed schema.sql
var schema string

// TestEnabled checks that disabling a monitor hides it from the active list.
func TestEnabled(t *testing.T) {
	pool, err := sql.Open(sqlite.DriverName, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := pool.Exec(schema); err != nil {
		t.Fatal(err)
	}

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	m := dashboard.Monitors()
	monitors := db.Query[dashboard.Monitor]()
	active := monitors.Filter(m.Enabled.Eq(true))
	ormtest.RequireCount(t, active, 2)

	if err := monitors.UpdateOne(t.Context(), 1, m.Enabled.Set(false)); err != nil {
		t.Fatal(err)
	}
	ormtest.RequireMissing(t, active.WhereID(1))
	ormtest.RequireExists(t, monitors.WhereID(1))
}
```

```bash
go test -run '^TestEnabled$' -count=1 .
```

The same `active` query runs before and after the update. Checkout disappears from the enabled list, but you can still find it by ID.

### Troubleshoot a Query

- **A model has no `Query` method.** Check `//orm:columns` and `TableName()`. Preview the changes with `ormgen sync -native -dir dashboard -diff`.
- **SQLite reports a missing table.** Check `ORM_DATABASE`. Each `:memory:` connection has its own database, so limit the [test pool](#testing) to one connection.
- **`First` or `ByID` returns `sql.ErrNoRows`.** Check filters and soft deletes. Use `All` when you expect a list that could be empty.
- **A named query rejects a filter.** Start from `db.Query[dashboard.Monitor]()`. Move the filter into the SQL file and regenerate.

## Performance

[Compare six clients on four databases](https://goforj.dev/performance#bench-database) by time, throughput, allocations, and bytes per operation.

With a fixed in-memory driver, reading 100 rows took 11.81 µs with `database/sql`, 47.89 µs with GORM, and 12.97 µs with GoForj ORM. These measurements exclude server execution, network latency, and disk I/O.

| Time per op | SQL | GORM | GoForj |
|---|---:|---:|---:|
| Look up one record | 663 ns | 2.35 µs | 999 ns |
| Read 100 rows | 11.81 µs | 47.89 µs | 12.97 µs |
| Read 1,000 rows | 93.15 µs | 410.61 µs | 99.78 µs |
| Load 8 parents with 4 children each | 5.96 µs | 27.30 µs | 6.38 µs |
| Dispatch an update | 129 ns | 1.78 µs | 521 ns |

| Allocations per op | SQL | GORM | GoForj |
|---|---:|---:|---:|
| Look up one record | 13 | 52 | 13 |
| Read 100 rows | 20 | 634 | 21 |
| Read 1,000 rows | 24 | 6,039 | 25 |
| Load 8 parents with 4 children each | 55 | 431 | 35 |
| Dispatch an update | 2 | 44 | 8 |

Each result is the median of 12 samples on an Apple M4 Max with Go 1.27.5, four Go CPUs, GORM v1.31.2, and GoForj ORM v0.14.0. The [fixed driver](benchmarks/isolated/driver_test.go) returns the same rows to every client.

[All 19 workloads](benchmarks/isolated/RESULTS.md) · [Raw samples](benchmarks/isolated/samples.csv) · [Reproduce the comparison](benchmarks/README.md) · [Batch inserts](benchmarks/README.md#compare-batch-inserts) · [Earlier database results](RESULTS.md)

<a name="where-to-start"></a>
<a name="query-index"></a>
<a name="query-cookbook"></a>
<a name="use-an-existing-database-stack"></a>

## Guides

| Guide | More examples |
| :--- | :--- |
| <a name="install-the-runtime-and-generator"></a><a name="start-with-your-tables"></a><a name="declare-relationships"></a><a name="preview-and-apply-the-changes"></a><a name="run-your-generated-models"></a><a name="keep-models-in-sync"></a><a name="field-storage"></a><a name="compress-and-encrypt-fields"></a><a name="store-structs-maps-and-slices"></a>[Models](docs/models.md) | Map existing columns, encrypt fields, and store JSON. |
| <a name="start-with-the-database-session"></a><a name="find-one-or-many"></a><a name="filter-a-boolean-column"></a><a name="combine-predicates"></a><a name="page-and-stream"></a><a name="load-relationships"></a><a name="filter-posts-and-comments"></a><a name="combine-sibling-and-nested-loads"></a><a name="load-nested-relationships"></a><a name="subqueries-and-joins"></a><a name="select-fields-and-values"></a><a name="aggregate-and-rank"></a>[Queries](docs/queries.md) | Combine subqueries, filter related rows, and build reports. |
| <a name="write-in-a-transaction"></a><a name="choose-a-write-method"></a><a name="when-hooks-run"></a><a name="insert-rows-and-children"></a><a name="update-selected-fields"></a><a name="handle-conflicts"></a><a name="defaults-and-concurrent-edits"></a><a name="edit-relationships-and-composite-keys"></a><a name="delete-and-restore"></a><a name="reuse-prepared-statements"></a><a name="transactions-and-locks"></a><a name="tables-without-keys"></a><a name="route-a-read"></a>[Writes](docs/writes.md) | Use hooks, prevent conflicting updates, and restore deleted rows. |
| <a name="when-does-the-query-run"></a><a name="add-a-join-to-a-model"></a><a name="return-a-custom-result"></a><a name="combine-rows-with-union"></a><a name="filter-by-a-boolean"></a><a name="filter-by-calendar-date"></a><a name="return-both-sides-of-a-join"></a><a name="update-rows-with-named-parameters"></a><a name="read-a-write-before-commit"></a><a name="write-a-report-without-a-model"></a><a name="generate-on-save-with-goforj"></a><a name="run-one-report-on-sqlite-and-mysql"></a><a name="rank-rows-in-sql"></a><a name="generate-the-sql-methods"></a><a name="use-explicit-sql"></a><a name="queries-that-need-sql"></a>[SQL](docs/sql.md) | Return custom results, name parameters, and run standalone reports. |
| <a name="test-a-query"></a><a name="troubleshooting"></a><a name="handle-query-errors"></a><a name="see-which-sql-ran"></a><a name="diagnose-common-surprises"></a><a name="measure-query-cost"></a>[Testing](docs/testing.md) | Diagnose errors, log SQL, and measure query cost. |
| [Sessions](SESSIONS.md) | Share transactions with sqlc, migrate from GORM, and scope queries to a tenant. |

### Reference

[API reference](https://pkg.go.dev/goforj.dev/orm) · [Query methods](docs/query-methods.md) · [Supported operations](docs/coverage.md) · [GORM comparison](docs/gorm-queries.md) · [Upgrade guide](GUIDE.md#existing-applications)

## Development

### Run the Example

From the repository root, run the [complete example](integration/examples/quickstart/main.go) with Go 1.27 or newer. It uses SQLite in memory. The repository includes the generated Go files.

```bash
go -C integration run ./examples/quickstart
# Checkout is up
# Monitor note: Production
# Check note: HTTP 200
```

Run the [cookbook tests](integration/cookbook_test.go) from the same repository root to check the reads and writes.

```bash
go -C integration test -run Cookbook .
```

See the [development checks](DESIGN.md#running-the-checks) and [module guide](MODULES.md) for tests and optional dependencies.

[MIT license](LICENSE) · [CI](https://github.com/goforj/orm/actions/workflows/ci.yml) · [Security checks](https://github.com/goforj/orm/actions/workflows/security.yml)
