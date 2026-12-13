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
  <a href="#quick-start">Quick start</a> ·
  <a href="#load-nested-relationships">Relationships</a> ·
  <a href="#generate-a-model-package">Model generation</a> ·
  <a href="#write-in-a-transaction">Writes</a> ·
  <a href="#performance">Performance</a> ·
  <a href="https://pkg.go.dev/goforj.dev/orm">API</a>
</p>

## Quick start

Load up to 50 enabled monitors in descending ID order, along with their check histories. The query returns a `[]dashboard.Monitor`. Each monitor carries its checks in a Go slice.

With an open SQLite pool and a request context, use the [dashboard models](dashboard) to build the query.

```go
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
active := dashboard.Monitor{}.Query(db).
	Where("enabled = ?", true).
	OrderByDesc("id")
monitors, err := active.Limit(50).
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

For a nonempty page, the ORM runs **two queries**. The first selects the monitors. The second fetches checks for all their IDs. The limit applies to monitors, so a monitor with 100 checks still occupies one place on the page. Reading `monitor.Checks` makes no database calls.

Run the [complete example](integration/examples/quickstart/main.go) from the repository root with Go 1.26 or newer. It creates an in-memory [SQLite](https://github.com/goforj/sqlite) database, records a check, then loads the notes below.

```sh
go -C integration run ./examples/quickstart
# Checkout up
# Checkout Production
# up HTTP 200
```

## Load nested relationships

The operations team labels the Checkout monitor "Production". A single check records "HTTP 200". Both notes live in the same table, and both owners have ID 1.

Reuse the `active` query above. Pass `dashboard.Check{}.WithNotes()` inside `WithChecks` for the check notes. Chain `WithNotes()` on the monitor query for the monitor notes.

```go
page, err := active.Limit(50).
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

The core uses only the Go standard library and supports Go 1.25. Keep your existing `database/sql` pool and driver. The generator requires Go 1.26 or newer.

Run these commands from your app module to add the runtime and install the CLI. If you used the preview imports, follow the [migration guide](GUIDE.md#existing-applications).

```sh
go get goforj.dev/orm@v0.1.0
go install goforj.dev/orm/cmd/ormgen@v0.1.0
```

### Start with your tables

These commands assume `ormgen` is on your path and your SQLite database has the [example tables](gorm/examples/dashboard/schema.sql). Skip `make:model` for models that already define a literal `TableName` method. See the [generator guide](GUIDE.md#generate-a-model-package) for PostgreSQL and MySQL connections.

```sh
export ORM_DATABASE=/path/to/app.sqlite
ormgen make:model -dir internal/uptime -table monitors
ormgen make:model -dir internal/uptime -table checks
ormgen make:model -dir internal/uptime -table notes
```

### Declare relationships

The generator infers supported foreign keys. Here, `checks.monitor_id` has no foreign key constraint. Use `HasMany` to link a monitor to its checks. For notes, `MorphMany` matches both the owner ID and the owner kind.

Add `import "goforj.dev/orm"` to both model files. In `internal/uptime/monitor.go`, add the monitor relationships.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

In `internal/uptime/check.go`, use the same note fields with the owner kind `"check"`.

```go
func (Check) Relationships(r orm.Relationships) {
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "check")
}
```

### Preview and apply the changes

Run these commands from the app's module root. Review the diff before you apply it.

```sh
ormgen sync -dir internal/uptime -diff
ormgen sync -dir internal/uptime
go mod tidy
ormgen sync -dir internal/uptime -check
```

The [dashboard model](dashboard/monitor.go) shows which fields the generator maintains.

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

Use `uptime.Monitor{}` and `uptime.Check{}` in place of the dashboard types in the quick start. Run `sync -check` in CI against a database with your migrations applied.

## Write in a transaction

The quick start inserts the monitor before it reads the page. With the same `db` handle, pass a pointer so the database can return the generated ID in `monitor.ID`.

```go
monitor := dashboard.Monitor{Name: "Checkout", Enabled: true}
if err := monitor.Query(db).Insert(ctx, &monitor); err != nil {
	return err
}
```

Each check adds a history row and changes the monitor's last status. Add this [update type](dashboard/monitor.go) to `internal/uptime/monitor.go` to change only the status column. An empty string clears the status. Other fields keep their values.

```go
type MonitorStatusUpdate struct{ LastStatus string }
```

Run sync again after you add the type. The generator writes the `Assignments` method that `UpdateOne` needs.

```sh
ormgen sync -dir internal/uptime
```

Add [RecordCheck](dashboard/check.go) to `internal/uptime/check.go` and import `context`. The function uses `tx` for both writes. If the monitor is missing, `UpdateOne` returns `sql.ErrNoRows` and the transaction rolls back the new check.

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

For multiple rows, see [bulk inserts, upserts, and updates](GUIDE.md#write-records).

## Use an existing database stack

- [Share a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc) with `db.BindTx(tx)` and `queries.WithTx(tx)` so a report can read uncommitted changes.
- [Migrate one GORM operation](SESSIONS.md#migrate-one-gorm-operation) on the same pool or transaction. The [compatibility module](gorm/README.md) accepts a `*gorm.DB`.
- [Route tenant requests](SESSIONS.md#route-before-querying) to a database and [scope visible rows](SESSIONS.md#enforce-visibility) within it.
- [Trace operations and collect metrics](SESSIONS.md#add-telemetry) with optional OpenTelemetry and Prometheus modules.

## Performance

The [isolated benchmarks](benchmarks/isolated/RESULTS.md) use a fixed in-memory driver to measure client work without network or database latency. These medians cover six samples on an Apple M4 Max with Go 1.27.5 and GORM v1.31.2.

| Client work | Handwritten SQL | GORM | GoForj ORM | Allocations per operation, GORM / GoForj |
|---|---:|---:|---:|---:|
| Read 100 rows | 11.51 µs | 47.12 µs | 12.09 µs | 634 / 24 |
| Read 1,000 rows | 89.79 µs | 407.14 µs | 92.24 µs | 6,040 / 28 |
| Register a nested preload | N/A | 186 ns | 136 ns | 6 / 3 |

The [database benchmarks](RESULTS.md) include execution on SQLite, PostgreSQL, and MySQL. In that run, GoForj had lower median latency than GORM in 25 of 30 cases. GORM was faster for 32-row bulk inserts on all three engines. GoForj retrieves each generated key.

Run `make bench` in the checkout for a local browser report. The [benchmark guide](benchmarks/README.md) covers repeat runs and comparisons between revisions.

## Development

Run the example and repository checks from the checkout with Go 1.26 or newer.

```sh
make example
make vet test-race
make check-generated
```

See the [module guide](MODULES.md) for optional dependencies and database tests.
