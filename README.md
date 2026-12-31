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
  <a href="#installation">Start here</a> ·
  <a href="#use-your-own-database">Your database</a> ·
  <a href="#write-queries-in-sql">SQL</a> ·
  <a href="#examples">Examples</a> ·
  <a href="#testing">Testing</a> ·
  <a href="#performance">Benchmarks</a> ·
  <a href="#reference">Reference</a>
</p>

<a name="start-with-the-model"></a>

## Quick Start

Load up to 50 enabled monitors and their checks, starting with the highest monitor ID.

```go
m := dashboard.Monitors()

active := db.Query[dashboard.Monitor]().
	Filter(m.Enabled.Eq(true)).
	Sort(m.ID.Desc()).
	Limit(50)

monitors, err := active.WithChecks().All(ctx)
```

`WithChecks()` fetches the check history in a second query. Even a monitor with 100 checks takes one slot on the page. Go catches a filter like `m.Enabled.Eq("yes")` at compile time because `Enabled` is a `bool`.

To find monitors that have failed a check, [write the join in `monitors.sql`](#write-queries-in-sql). The generated method returns `[]dashboard.Monitor` too.

```go
down, err := db.Query[dashboard.Monitor]().
	ByCheckStatus("down").
	All(ctx)
```

[Build the app below](#installation) or [run the example in this repository](#run-the-example).

<a name="generate-a-model-package"></a>

## Installation

Start in an empty directory with Go 1.27 or newer, the `sqlite3` command, and a POSIX shell. Keep the same terminal open so the generator and your program use the same database.

```bash
go mod init example.com/app
go get goforj.dev/orm@v0.14.1
go get goforj.dev/sqlite@v1.0.1
go install goforj.dev/orm/cmd/ormgen@v0.7.0
export ORM_DATABASE="$PWD/uptime.db"
```

If your shell cannot find `ormgen`, add your Go binary directory to `PATH`. The default is `$(go env GOPATH)/bin`. You only need sqlc for [handwritten SQL](#write-queries-in-sql).

### Create the Tables

Checkout has failed twice. Search has passed once. Worker is disabled and has no checks.

```bash
sqlite3 "$ORM_DATABASE" <<'SQL'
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
SQL
```

### Generate the Models

Create a Go struct for each table. Then generate the methods that query them.

```bash
ormgen make:model -dir dashboard -table monitors
ormgen make:model -dir dashboard -table checks
ormgen sync -native -dir dashboard
```

Open `dashboard/monitor.go`. The foreign key on `checks.monitor_id` gives `Monitor` a `Checks []Check` field. The generator writes `Monitors()` and `WithChecks()` to `dashboard/queries_gen.go`.

### Run Your First Query

Save this program as `main.go` beside `go.mod`. It lists enabled monitors by name.

```go
// Command uptime lists enabled monitors in a local SQLite database.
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

// run opens the same database that ormgen read.
func run(ctx context.Context) error {
	pool, err := sql.Open(sqlite.DriverName, os.Getenv("ORM_DATABASE"))
	if err != nil {
		return err
	}
	defer pool.Close()

	db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
	monitors := db.Query[dashboard.Monitor]()
	m := dashboard.Monitors()
	rows, err := monitors.
		Filter(m.Enabled.Eq(true)).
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

Run it in the same directory. The filter leaves out Worker.

```bash
go mod tidy
go run .
# Checkout
# Search
```

Change `Eq(true)` to `Eq(false)` and run it again. This time you get `Worker`. Changing a filter in Go takes no generation step.

<a name="add-the-join-in-accountssql"></a>

## Write Queries in SQL

Find enabled monitors that have ever failed a check. Keep the same database, Go model, and loop that prints the names.

Put [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) on your `PATH`. Save this query as `dashboard/monitors.sql` beside `monitor.go`. The filename matches the table.

```sql
-- name: ByCheckStatus :many
SELECT DISTINCT m.*
FROM monitors AS m
JOIN checks AS c ON c.monitor_id = m.id
WHERE m.enabled = TRUE AND c.status = ?
ORDER BY m.name;
```

`ByCheckStatus` names the Go method. The sqlc annotation `:many` allows multiple rows. `DISTINCT` returns Checkout once even though two checks match. Selecting `m.*` returns every mapped column from one monitor.

Regenerate the methods. The second command checks for stale files in CI.

```bash
ormgen sync -native -dir dashboard
ormgen sync -native -dir dashboard -check
```

In `main.go`, keep `monitors := db.Query[dashboard.Monitor]()`. Replace the lines from `m := dashboard.Monitors()` through `All(ctx)` with this call.

```go
rows, err := monitors.
	ByCheckStatus("down").
	All(ctx)
```

Run the same program.

```bash
go run .
# Checkout
```

Try `"up"`. Both Checkout and Search have passed at least once. The join searches the entire history, even though Checkout is currently down.

**Put every filter in the SQL.** Start with a fresh model query. Include any tenant conditions, soft-delete checks, sort order, and limits in the statement. Calling `Filter` before `ByCheckStatus` returns an error when you run it. Sessions with policies, table routing, resolvers, or shards return `orm.ErrScope`.

| Statement | How to run it with ormgen v0.7.0 |
| :--- | :--- |
| Model `SELECT :many` | Finish with `All(ctx)` or `First(ctx)`. |
| Model `SELECT :one` | Finish with `First(ctx)`. Write `LIMIT 1` in SQL if the database should return at most one row. |
| Write, statement starting with `WITH`, or standalone report | Pass `ctx` first. The method runs immediately. |

GoForj v0.64.0 [manages an older generator](docs/sql.md#generate-on-save-with-goforj). It reads `monitor.sql` and uses `monitors.ByCheckStatus(ctx, "down")`. If you already use named SQL, [check how SELECT calls change](GUIDE.md#regenerate-model-sql) before regenerating.

## Use Your Own Database

The ORM core uses only the Go standard library. Keep your database driver and install the runtime and generator from your module root.

```bash
go get goforj.dev/orm@v0.14.1
go install goforj.dev/orm/cmd/ormgen@v0.7.0
```

Pass your existing `*sql.DB` to `orm.Open`. Your application owns the pool and closes it at shutdown.

```go
db := orm.Open(pool, orm.Config{
	Dialect: orm.SQLite,
})
```

Set `ORM_DATABASE` to your migrated development database. Match the dialect in `orm.Open` to the driver you pass to both `make:model` and `sync`.

| Database | Generator flag | Runtime dialect |
| :--- | :--- | :--- |
| SQLite | `-driver sqlite` (default) | `orm.SQLite` |
| PostgreSQL | `-driver postgres` | `orm.Postgres` |
| MySQL or MariaDB | `-driver mysql` | `orm.MySQL` |

Already have a struct? Skip `make:model`. Add `//orm:columns` above the struct and return a string literal from `TableName()`. The [monitor model](#define-the-monitor-model) shows both.

For a PostgreSQL `accounts` table, generate the model and preview the query methods before writing them.

```bash
ormgen make:model -driver postgres -dir models -table accounts
ormgen sync -native -driver postgres -dir models -diff
ormgen sync -native -driver postgres -dir models
```

After a migration, update the Go fields you want to map and run `sync` again. Keep your methods outside the generated relationship markers. Commit the models, any SQL files, and `queries_gen.go` together so builds can run without a database.

## Examples

| Task | Examples |
| :--- | :--- |
| Read | [Find by ID](#find-and-filter) · [Combine filters](#combine-filters) · [Select values and count rows](#select-values-and-count-rows) · [Inspect SQL](#inspect-the-sql) |
| Page | [Offset and total](#page-through-results) · [Cursor](#continue-from-a-cursor) · [Batches](#process-rows-in-batches) |
| Relationships | [Load checks](#load-related-checks) · [Count checks](#count-checks-instead) · [Find missing checks](#find-monitors-without-checks) · [Define relationships](#define-the-monitor-model) · [Load nested notes](#load-nested-notes) · [Join and rank](#join-checks-and-rank-monitors) |
| Write | [Insert](#create-a-monitor) · [Update](#update-one-field) · [Transaction](#record-a-check-in-a-transaction) · [Upsert](#upsert-by-name) · [Delete](#delete-by-id) |

The read examples use the [SQLite data you created above](#create-the-tables). This table lists checks oldest first.

| ID | Name | Enabled | Checks |
| --- | --- | --- | --- |
| 1 | Checkout | Yes | up, down, down |
| 2 | Search | Yes | up |
| 3 | Worker | No | None |

### Find and Filter

The examples below start with `db` and `ctx` from [your first query](#run-your-first-query). Use these bindings for each example. Check `err` before using a result.

```go
m := dashboard.Monitors()
c := dashboard.Checks()

monitors := db.Query[dashboard.Monitor]()
checks := db.Query[dashboard.Check]()
active := monitors.Filter(m.Enabled.Eq(true))
failed := checks.Filter(c.Status.Eq("down"))
```

`dashboard.Monitors()` copies the column bindings without allocating or opening a connection. Building `active` leaves `monitors` unchanged, so you can still query disabled rows.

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

For the latest failed check, sort by descending ID before calling `First`.

```go
latest, err := failed.Sort(c.ID.Desc()).First(ctx)
```

To load several monitors, pass their IDs together. An empty slice matches no rows.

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

To see which statements actually run, add `Debug()` to one query. With the default logger, the monitor lookup and the check lookup appear on standard error.

```go
rows, err := active.Debug().WithChecks().All(ctx)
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

To process all three monitors, read two rows at a time. `Batches` closes each page before calling your function, so the callback can use the same pool.

```go
processed := 0
err = monitors.Batches(ctx, 2, func(batch []dashboard.Monitor) error {
	processed += len(batch)
	return nil
})
```

`processed` is 3. For one row at a time, use `Each`. It keeps a connection open while the callback runs.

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

<a name="summarize-the-same-page"></a>

### Count Checks Instead

For totals, reuse the `active` query from the [quick start](#quick-start) with a plain Go struct. `Summary` needs no tags or generated code.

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

One query returns a `[]Summary` with a row for each matching monitor. With the [example data](#create-the-tables), Checkout has three checks and Search has one.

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

In a new function with `ctx` and `db`, use `monitors` from [Find and Filter](#find-and-filter) to add Billing. Pass a pointer so `Insert` can set `monitor.ID`.

```go
monitor := dashboard.Monitor{Name: "Billing", Enabled: true}
err := monitors.Insert(ctx, &monitor)
```

### Update One Field

After checking the insert error, disable Billing by ID. Select the field with `m` from [Find and Filter](#find-and-filter).

```go
id := monitor.ID
err = db.Query[dashboard.Monitor]().
	UpdateOne(ctx, id, m.Enabled.Set(false))
```

`Set(false)` leaves the name and last status intact. If no visible row matches, `UpdateOne` returns `sql.ErrNoRows`. Use `Save` with a complete record when you need model callbacks.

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

The [unique constraint on `name`](#create-the-tables) makes it a conflict target. Use `monitors` and `m` from [Find and Filter](#find-and-filter) to insert Worker. If Worker already exists, update only `Enabled`.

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

Import `goforj.dev/orm/ormtest` in a Go test. With an empty test database and the [monitors table](#create-the-tables) in place, insert a row and look it up by its generated ID.

```go
row := ormtest.Insert(t, db, dashboard.Monitor{Name: "edge", Enabled: true})
q := db.Query[dashboard.Monitor]()
ormtest.RequireExists(t, q.WhereID(row.ID))
got := ormtest.First(t, q.WhereID(row.ID))
if got.Name != row.Name {
	t.Fatalf("name = %q, want %q", got.Name, row.Name)
}
```

`ormtest.First` fails the test if no row matches. Use `RequireMissing` to check a delete or `RequireCount` to check the number of matches.

### Troubleshoot a Query

| Symptom | What to check |
| :--- | :--- |
| A model has no `Query` method | Check `//orm:columns` and `TableName()`. Run `ormgen sync -native -dir dashboard -diff` against the migrated database. |
| SQLite reports a missing table | Check `ORM_DATABASE`. With `:memory:`, each connection has its own database. Use `pool.SetMaxOpenConns(1)` for a single in-memory test database. |
| `errors.Is(err, sql.ErrNoRows)` | `First` and `ByID` found no visible match. Check filters and soft deletes. Use `All` when zero rows are a normal result. |
| A named query rejects a filter | Start from `db.Query[dashboard.Monitor]()`. Move the filter into the SQL file and regenerate. |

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
