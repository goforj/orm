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
  <a href="#api">API</a> ·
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

A nonempty page takes two queries, one for the monitors and one for their checks. Iterating over `monitor.Checks` issues no further queries.

## Generate a model package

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

| Category | Functions |
|---:|---|
| Reads | [Query, Where, OrderByDesc, Limit, WithChecks, All](#quick-start) |
| Writes | [Open, Insert](#insert-a-monitor) |
| Transactions | [Transaction, UpdateOne](#record-a-check) |
| Relationships | [HasMany, MorphMany](#declare-relationships) |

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
