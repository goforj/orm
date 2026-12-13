# Typed monitoring models over GORM

Run `go -C gorm run ./examples/monitoring` to create a monitor, record a failed check, disable the monitor in the same transaction, and load its history. The program uses SQLite in memory.

```text
checkout: enabled=false, checks=1, check #1=down
```

## Discover models and infer relationships

The POC's `ormgen make:model` command scaffolds a Go struct from an existing table. Its `TableName() string` method identifies the table. After a migration, `ormgen sync` scans the app for those methods and reads foreign keys from the database. Both commands run locally. The shipped GoForj CLI still uses its existing model maker.

For an app with a migrated SQLite database, build the prototype from this checkout, then run it from the app directory. The example assumes tables named `monitors` and `checks` with integer primary keys. The app module must resolve `github.com/goforj/orm/gorm` for the generated store to compile.

```sh
go -C cmd/ormgen build -o /tmp/ormgen .
cd /path/to/app
export ORM_DATABASE="$PWD/app.db"
/tmp/ormgen make:model -table monitors -dir internal/uptime
/tmp/ormgen make:model -table checks -dir internal/uptime
/tmp/ormgen sync -store
```

If `checks.monitor_id` references `monitors.id`, sync adds `Monitor *Monitor` to `Check` and `Checks []Check` to `Monitor`. A unique foreign key gives the parent a single pointer. A nullable foreign key gives the child a nil parent when the column is NULL. An unconstrained `monitor_id` stays scalar until a model declares a relationship. Sync considers constraints between mapped tables, including incoming references.

You can keep repository methods in the same file as the struct. Sync updates fields between `//orm:begin relationships` and `//orm:end relationships` and writes `store_gen.go` beside the models. It follows files moved within the module and removes stale generated fields when you drop a constraint. Running sync twice on the same inputs produces the same files. For a nonconventional SQL column, the generator accepts a trailing `//orm:column probe_ref` on a scalar field.

Set `ORM_DATABASE` to the database DSN and pass `-driver postgres` for PostgreSQL or `-driver mysql` for MySQL 8.4. Include `parseTime=true` in a MySQL DSN when reading timestamps. Discovery uses the active Go build context within one module. Sync generates navigation fields for relationships within a package. A foreign key into another package stays a scalar on the local model. An ambiguous inverse within a package gives a diagnostic before any files change. Explicit typed declarations handle custom names, join-table traversal, and polymorphic owners. The [schema workflow test](../cmd/ormgen/sync_test.go) builds a new app, moves its source, and verifies regeneration on SQLite and PostgreSQL. The [MySQL schema contract](../cmd/ormgen/mysql_test.go) scaffolds a fresh app and runs its generated queries against MySQL.

## Declare a relationship without a foreign key constraint

Suppose `checks.probe_ref` contains a monitor ID and allows NULL. Declare what it means in the monitor model's source file.

```go
func (Monitor) Relationships(s *Store) {
	s.HasMany(s.Monitors.Checks, s.Checks.ProbeRef, s.Checks.Monitor)
}
```

Run `ormgen sync`. The generator adds `Checks []Check` to `Monitor` and `Monitor *Monitor` to `Check`. If the migration added `probe_ref` after scaffolding, sync also maps it as a scalar on `Check`. The same call accepts required and nullable keys.

Load `store.Monitors.With(store.Monitors.Checks)` to read the collection, or `store.Checks.With(store.Checks.Monitor)` to read its owner. A NULL reference yields a nil owner. A populated reference to a missing owner returns an error when that owner is requested. The declaration affects generation and reads. The database continues to accept writes according to its own constraints.

## Traverse loaded records

Request the paths you will use. The query below loads each monitor's checks and each check's notes. Once it returns, ordinary Go loops read the results in memory.

```go
m, c := store.Monitors, store.Checks
monitors, err := m.With(m.Checks.With(c.Notes)).All(ctx)
if err != nil {
	return err
}
for _, monitor := range monitors {
	for _, check := range monitor.Checks {
		for _, note := range check.Notes {
			fmt.Println(monitor.Name, check.Status, note.Body)
		}
	}
}
```

The loader shares requested prefixes. Loading 300 monitors, 301 checks, and 301 notes takes three SELECTs on PostgreSQL and MySQL and five on SQLite. Iterating over the result added zero SELECTs. A reverse relationship loads only when the requested path includes it. The [nested load test](../gorm/nested_test.go) follows a path back through the parent and checks the stopping depth.

## Query models from two packages

Start a query on a model by passing the active GORM database or transaction. The [dashboard query](../gorm/examples/dashboard/dashboard.go) loads enabled monitors with their checks and notes.

```go
check := uptime.Check{}
monitors, err := uptime.Monitor{}.Query(db).
	Where("enabled = ?", true).
	WithChecks(check.WithNotes()).
	All(ctx)
```

Use placeholders for filter values. The database checks column names when the query runs. Go checks each relationship selection at compile time. To also show owners from the accounts package, collect the owner IDs and look them up together.

```go
owners, err := accounts.User{}.Query(db).ByIDs(ctx, ids)
```

Each model remains an ordinary Go struct. `Query` starts at the table even when called on a populated record. Use `ByID(ctx, id)` to select one record. A dashboard row holds `row.Monitor.Checks` and an optional `row.Owner`. Pass the same transaction handle to both queries to read uncommitted writes.

Run `go -C gorm test -v ./examples/dashboard` for the SQLite example. To generate these methods in a fresh app, apply the [schema](../gorm/examples/dashboard/schema.sql), set `ORM_DATABASE`, and run `ormgen sync -model-queries` in the app directory. Sync writes one `queries_gen.go` per model package. It contains the column mappings, `Query(db)`, and typed `WithX` methods. Relationship fields such as `Checks []Check` stay on the models. Keep handwritten helpers beside the model or in another ordinary Go file. The shared ORM implements connection binding, batched loading, and nested traversal. If your package uses the earlier inline query blocks, run `ormgen sync` to migrate them. Sync removes those blocks and keeps handwritten methods. Converting an existing package replaces its sync-generated store, so migrate callers to model queries. Model queries support nested eager loading for schema-inferred relationships and explicit one-to-one and one-to-many relationships within a package. The store example also covers custom relationship hooks.

If you used the previous POC, replace `q.Fields.Name.Eq(name)` with `Where("name = ?", name)` and `q.With(monitor.WithChecks())` with `q.WithChecks()`. For an existing map-based write, change `q.Update(ctx, id, columns)` to `q.UpdateByID(ctx, id, columns)`. For a struct update, call `q.Where("id = ?", id).Update(ctx, changes)` and check the affected-row count. Call key-scoped writes and `ByIDs` on the root query. Finish filtered queries with `All` or `ByID`.

### Declare relationships on a query model

The dashboard stores the monitor ID on each check without a foreign key constraint. Declare the relationship in the monitor's file:

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
}
```

Run `ormgen sync`. It reads the declaration from Go source, checks the column against the database, and generates both navigation fields: `Monitor.Checks` and `Check.Monitor`. Use `monitor.Query(db).WithChecks()` or `check.Query(db).WithMonitor()` to load them. A database foreign key can still supply a relationship automatically. If you used a handwritten collection in the earlier POC, replace that field with the declaration before running sync.

Use `HasOne` for a single dependent. When two child keys point to the same parent, give each parent collection a name:

```go
func (u User) Relationships(r orm.Relationships) {
	r.HasOne(Profile{}.UserID)
	r.HasMany(Ticket{}.CreatedByID, u.CreatedTickets)
	r.HasMany(Ticket{}.AssignedToID, u.AssignedTickets)
}
```

This generates `user.Query(db).WithCreatedTickets().WithAssignedTickets().WithProfile()` and `ticket.Query(db).WithCreatedBy().WithAssignedTo()`. Sync derives the inverse role from the Go key name. A requested `HasOne` yields a nil pointer for a missing dependent and returns an error for multiple matches. The database migration owns any uniqueness constraint.

The destination selector, such as `u.CreatedTickets`, can refer to a field that sync will generate on its first run. Run sync before compiling the new declaration.

### Load notes with different owner types

A note stores its owner's integer ID and a string identifying the owner type. Declare the stored value on each owner. In the dashboard, `Monitor.Relationships` includes this call:

```go
r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
```

The check model uses the same fields with the stored value `"check"`. Both models gain a `Notes []Note` field. Load the monitor's notes and each check's notes together:

```go
monitor, err := uptime.Monitor{}.Query(db).
	WithNotes().
	WithChecks(uptime.Check{}.WithNotes()).
	ByID(ctx, id)
```

From the other direction, `note.Query(db).WithMonitor().WithCheck()` loads a typed pointer for the matching owner. The stored kind determines which pointer is populated when a monitor and a check share an ID. Keep the kind values stable across Go type renames.

### Load several relationships

A check detail page can request notes on the current check and the full check history of its monitor. Pass the root relationships together to `With`. Pass child selections to descend into a relationship.

```go
check, monitor := uptime.Check{}, uptime.Monitor{}
detail, err := check.Query(db).
	With(check.WithNotes(), check.WithMonitor(monitor.WithChecks(check.WithNotes()))).
	ByID(ctx, id)
```

For a monitor page, pass sibling selections to `WithChecks`. Each argument names one branch from a check. The compiler checks the model type at each step.

```go
rows, err := monitor.Query(db).WithChecks(
	check.WithNotes(),
	check.WithMonitor(monitor.WithChecks()),
).Limit(3).All(ctx)
```

This loads `Checks.Notes` and `Checks.Monitor.Checks`. Both branches share the first check batch. The query stops at the last field you requested, including when a path visits the same model again. In the [nested selection test](../gorm/examples/dashboard/nested_test.go), three monitors take five SELECTs on SQLite and PostgreSQL. Traversing the returned records uses the values already in memory.

## Query a relationship without storing it on the record

The [monitor model](../gorm/examples/fieldless/monitor.go) contains `ID`, `Name`, and `Enabled`. Its file also defines two methods on the monitor table. Use `Checks` when you have one monitor ID.

```go
checks, err := store.Monitors.Checks(ctx, monitorID)
```

`Checks` reads the checks table once. An ID with no matching checks returns an empty slice. To look up a check's owner, use `store.Monitors.ByID(ctx, check.MonitorID)`.

For a list you already loaded, `ChecksByMonitor` returns a `map[MonitorID][]Check`. Each monitor has an entry, including those with an empty history.

```go
byMonitor, err := store.Monitors.ChecksByMonitor(ctx, monitors)
```

PostgreSQL and MySQL load up to 2,048 distinct scalar IDs per SELECT. SQLite, composite keys and per-parent limits keep a budget of 256 key parameters. A handler that always returns a monitor and its checks can put both in its response type.

## Declare relationships on the model

[Monitor](../gorm/internal/testapp/models/monitor.go) and [Check](../gorm/internal/testapp/models/check.go) are ordinary Go structs. Each model can declare a `Relationships(*Store)` method in its own file. Each store invokes those methods during construction. The prototype exposes `HasMany` on the store. Sync checks the collection, child key, and inverse in direct calls inside `Relationships` and reports model or key mismatches at their source location. The Go compiler checks each argument’s role. Store construction checks their concrete types and ownership before installing either loader. The other three relationship forms use the existing typed package helpers.

```go
func (Monitor) Relationships(s *Store) {
	m := s.Monitors
	s.HasMany(m.Checks, s.Checks.MonitorID, s.Checks.Monitor)
	orm.HasOne(m.Profile, m.ID, s.Profiles.MonitorID, s.Profiles.Monitor)
	orm.ManyToMany(m.Tags, s.MonitorTags.MonitorID, s.MonitorTags.TagID, s.Tags.Monitors)
	orm.PolymorphicMany(m.Notes, s.Notes.OwnerKind.Eq(MonitorOwner), s.Notes.OwnerID)
}
```

`Check.Relationships` declares its own notes with the discriminator `"check"`. A monitor and a check can have the same numeric ID and receive different notes. The database migrations own foreign keys and uniqueness constraints. Write a join model explicitly to add or remove a tag.

After changing the model fields, run `go -C gorm generate ./internal/testapp/models`. One generated Go file supplies the typed columns and association destinations for the model package. The [generator directive](../gorm/internal/testapp/models/models.go) names the tables and the nonconventional SQL column `probe_ref` for `Check.MonitorID`. Relationship declarations use Go fields throughout. This example uses the offline generator. It derives the embedded relationship structs from the typed declarations and runs without a database or relationship YAML file.

## Read and write

```go
store := models.NewStore(db) // db is the application's *gorm.DB.
m := store.Monitors
monitors, err := m.Where(m.Enabled.Eq(true)).With(m.Checks).All(ctx)
```

`With` opts into a batched read. Collection fields are nil when omitted and non-nil empty slices when requested and empty. A missing one-to-one profile gives a nil pointer. A missing required parent fails the read. Root and direct relation reads use primary-key order. Many-to-many collections use join-row primary-key order. Separate SELECTs use the transaction isolation configured on the connection.

```go
check := models.Check{MonitorID: id, Status: "down"}
err := store.Transaction(ctx, func(ctx context.Context) error {
	if err := store.Checks.Insert(ctx, &check); err != nil {
		return err
	}
	return m.Update(ctx, id, m.Enabled.Set(false))
})
```

Use the callback context throughout the transaction. A successful insert sets the database-generated ID on the supplied record. Treat that ID as provisional until commit succeeds. Inserts write mapped non-key scalar fields, including their zero values. Updates write only the supplied assignments, so `store.Checks.Note.Set(nil)` explicitly clears a nullable column. Deletes are physical and key-scoped. Inserts and updates leave relationship fields alone. The [repository](../gorm/internal/testapp/monitoring/repository.go) returns a check only after commit succeeds.

## Use an existing GoForj transaction

```go
store := models.OpenStore(
	func(ctx context.Context) (*gorm.DB, error) {
		return connections.For(ctx).Default()
	},
	connections.Transaction,
)
```

In a GoForj app, `store.Transaction` now delegates to the existing registry. An app can mix a typed write and a raw GORM query inside the same callback, with the same visibility, rollback, and nested-transaction policy. GORM owns SQL execution, connection handling, dialect quoting, and callbacks. The wrapper owns the projections, field assignments, and batched loading. Writes pass explicit column maps to GORM. Existing GORM model hooks, automatic timestamps, soft deletes and association saves therefore need explicit treatment when porting a repository.

## Reproduce the checks

- `make test-race` covers SQLite, generator validation, and five intentional compile failures.
- `./scripts/test-postgres` runs the same contract on SQLite and a temporary PostgreSQL 16 Docker container. Both engines exercise the four relationship forms, generated IDs, explicit zero and NULL writes, rollback, foreign key failures, and missing rows. The test counts two SELECTs on PostgreSQL and three on SQLite for 300 monitors with one collection.
- `./scripts/test-forj` builds a pinned GoForj CLI with the [one-line experimental renderer change](../testdata/forj/omit-relationship-yaml.patch). It creates a SQLite API app in a temporary directory, generates that app's store from its own Go structs, rerenders it, checks generated parity and verifies both spellings of the relationship YAML file are absent. The script also uses the SQLite CLI to create a timestamped schema, scaffolds the model queries, and compares their files across a render and two syncs. The registry tests check nullable timestamps, scoped eager loading, and transaction rollback. Set `GOFORJ_CHECKOUT` to an existing framework clone containing the pinned revision to use local source.
- `make vet` checks all POC packages.

## Scope of the experiment

The original experiment used integer keys and SQLite and PostgreSQL. The model-first API now also supports string and composite identities, keyset pagination and server defaults. The driver contracts run on SQLite, PostgreSQL and MySQL. See the README for current capabilities and the [repository migration guide](../gorm/README.md#migrate-a-repository-from-gorm-tags-or-relationship-yaml) before moving a legacy model.

The stock framework currently emits `.db-relationships.yaml` for its legacy model maker. The experimental renderer omits the starter file and leaves existing owner files alone. Port one repository at a time. Compare each legacy relationship with its typed declaration and verify its behavior before removing the app's old file. The POC includes no automatic conversion.
