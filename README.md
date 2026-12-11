<!-- Generated from docs/readme.md.tmpl and executable example source by make generate. -->
<h1 align="center">GoForj ORM</h1>
<p align="center"><img src="docs/assets/logo.png" alt="GoForj ORM" width="250"></p>

Declare relationships on Go models and batch-load the paths a query needs. The shared runtime uses the application's GORM connection or transaction.

## Quick start

From a private checkout, run `go run ./examples/quickstart`. The program creates a monitor and a check in SQLite and runs this query:

```go
monitors, err := uptime.Monitor{}.Query(db).
	Where("enabled = ?", true).
	OrderBy("name").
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

The quick start calls [`RecordCheck`](examples/dashboard/uptime/check.go) to insert each observation and update the monitor's status in one GORM transaction. Both model queries use the callback's `tx`. A failed status update rolls back the observation.

A generated patch takes the model's Go field names and types. To pause several monitors and clear their last status in one SQL update:

```go
changes := uptime.MonitorPatch{Enabled: orm.Set(false), LastStatus: orm.Set("")}
err := uptime.Monitor{}.Query(db).Patch(ctx, changes, monitorIDs...)
```

Omit a field to keep its stored value. For a nullable field such as `OwnerID`, use `orm.Set[*int64](nil)` to write SQL NULL. `Patch` requires at least one primary key and returns `gorm.ErrRecordNotFound` if none match.

## API

| Category | Functions |
| --- | --- |
| Model declarations | [HasMany and MorphMany](#hasmany-and-morphmany) |
| Model queries | [Query, Where, OrderBy, WithChecks and All](#quick-start) |

### HasMany and MorphMany

The monitor model declares its check history and its notes. Sync reads the field selectors and generates both navigation fields and typed query methods in the model package.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

Run the generator from the checkout against an app's migrated SQLite database:

```sh
ORM_DATABASE=/path/to/app.db go run ./cmd/ormgen sync -model-queries -dir /path/to/app
```

For PostgreSQL, set `ORM_DATABASE` to the DSN and add `-driver postgres`. Each model package gets one `queries_gen.go`. Shared query execution lives in `github.com/goforj/orm`.

## Development status

Private development preview. The current runtime supports a single generated integer primary key mapped to an `int64` model field. A requested reference to a missing parent returns an error. Test a port's writes and callbacks against the existing application. See the [design and migration notes](docs/prototype.md).

## Examples and development

- [Model-first quick start](examples/quickstart/main.go)
- [Dashboard query with nested preloads](examples/dashboard/dashboard.go)
- [Transactional store example](examples/monitoring/main.go)

Run `make test`, `make vet`, and `make check-generated` from the checkout. Run `make test-postgres` with Docker for the PostgreSQL contract. The module requires Go 1.25 or later. Regeneration of the example schema uses the SQLite CLI.
