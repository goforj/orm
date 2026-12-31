# GoForj ORM guide

[Quick start](README.md#quick-start) · [Existing applications](#existing-applications) · [Relationships](#relationships) · [Read a graph](#read-a-graph) · [Query shapes](#choose-a-query-shape) · [Write records](#write-records) · [Transactions and hooks](SESSIONS.md)

## Generate a model package

Use Go 1.27 or newer for native models. In your application module, install the runtime and generator shown below. Put the Go binary directory on your path and set `ORM_DATABASE` to a SQLite database with the [dashboard tables](dashboard/schema.sql).

```sh
go get goforj.dev/orm@v0.14.0
go install goforj.dev/orm/cmd/ormgen@v0.6.1
export ORM_DATABASE=/path/to/app.sqlite
ormgen make:model -dir internal/uptime -table monitors
ormgen make:model -dir internal/uptime -table checks
ormgen sync -diff -dir internal/uptime
ormgen sync -dir internal/uptime
go mod tidy
ormgen sync -check -dir internal/uptime
```

Run `ormgen -h` for the workflow or `ormgen sync -h` for sync options. For PostgreSQL or MySQL, pass `-driver postgres` or `-driver mysql` on each command with a matching DSN. Skip `make:model` if your models already have literal `TableName` methods. Sync recognizes value and pointer receivers. Return the table name as a string literal. A constant or helper call cannot identify the table. Sync stops before removing existing bindings if the method becomes dynamic.

In the dashboard example, edit [monitor.go](dashboard/monitor.go) and [check.go](dashboard/check.go) to change fields, relationships or update types. Run `sync -diff` to preview changes against the live schema. In your models, `sync` maintains the fields between `//orm:begin relationships` and `//orm:end relationships`. Keep your own methods outside those markers. The generator replaces [queries_gen.go](dashboard/queries_gen.go) as a whole, once per package. If you remove the last model, the next sync removes the generated file. Preview that deletion with `sync -diff`.

Run `sync -check` in CI against a database with your migrations applied. Models can omit columns. Each mapped scalar field must point to an existing column, and two fields cannot share one column. If a migration renamed a column, update the field or add a trailing comment such as `//orm:column display_name` and preview the change with `sync -diff`.

### SQLite connections

The generator accepts `-driver sqlite` and a file path in `ORM_DATABASE`. Your application chooses its own SQLite driver. Keep `orm.SQLite` as the dialect when changing drivers.

With Go 1.27 or newer, run `go get goforj.dev/sqlite@v1.0.1` and import `goforj.dev/sqlite`. The [quick start](integration/examples/quickstart/main.go) uses `sql.Open(sqlite.DriverName, ":memory:")`. For a persistent database, pass a filename instead. Use the driver's constant because the name `"sqlite"` can refer to another registered driver.

For GORM, import `goforj.dev/sqlite/gorm` and keep calling `gorm.Open(sqlite.Open(path))`. If you already supply a pool to the ORM, you can continue using your existing driver.

### Existing applications

#### Regenerate Model SQL

Check the standalone generator with `ormgen version`. For older binaries, run `go version -m "$(command -v ormgen)"` and read the `mod` line for `goforj.dev/orm/cmd/ormgen`. For generation on save, [check the version pinned by your GoForj CLI](docs/sql.md#generate-on-save-with-goforj).

The generator in this checkout recognizes both `account.sql` for a model named `Account` and `accounts.sql` for its declared table. Keep named statements in one of those files. Move unrelated SQL files with matching names and `-- name:` annotations outside the model package.

If you generated methods with ormgen v0.6.1, your checked-in Go files still work. Preview the changes with `ormgen sync -native -diff -dir internal/models` before [regenerating](docs/sql.md#generate-the-sql-methods). Go cannot expose two signatures for the same method. After regeneration, move the context to the end of each model SELECT.

| Annotation | Previous call | New call |
| --- | --- | --- |
| `:many` | `accounts.Tagged(ctx, 7, "gold")` | `accounts.Tagged(7, "gold").All(ctx)` |
| `:one` | `accounts.Summary(ctx, params)` | `accounts.Summary(params).First(ctx)` |

Keep passing `ctx` first to writes, statements beginning with `WITH`, and standalone reports. Check the column order on full model reads. If the database lists the primary key second, replace `SELECT *` with the column list that `sync` suggests.

On MySQL and MariaDB, a model SELECT parameter for a mapped Boolean `TINYINT(1)` column now takes `bool` or `*bool`. Replace numeric flags with `true` or `false` and check the generated parameter struct. [Numeric fields](docs/sql.md#filter-by-a-boolean) keep their integer argument types.

Check [custom results that combine rows](docs/sql.md#combine-rows-with-union), including standalone reports. A field such as `DisplayName string` becomes `DisplayName *string` when another branch can return NULL. Computed values can also gain pointers when the generator cannot prove they are required. Handle `nil` before reading the value. If the generator reports incompatible types, cast the corresponding columns to a common type.

When regenerating, check any query that returns a full model, including `WITH` statements. Use a single table alias for all its columns. For an optional record in a left join, use [`sqlc.embed`](docs/sql.md#return-both-sides-of-a-join) and check the resulting pointer for `nil`. To combine fields from different records, give one of the fields a distinct alias for a [custom result](docs/sql.md#return-a-custom-result).

Review partial results on the optional side of a join, including PostgreSQL `RETURNING` columns selected from joined tables. For example, a compressed `string` now generates a `*string` when the result can be NULL. Check for `nil` before dereferencing it. For embedded models with nullable scanner fields, use the runtime from this checkout to handle NULL on a present record.

Use the same generator in development and CI. Older generators report `schema sync does not own` for files marked `model SQL v2`. This protects the new methods from an accidental downgrade. Check the [GoForj CLI pin](docs/sql.md#generate-on-save-with-goforj) before adopting model SQL in a managed build.

#### Verify a migration

Start with [one operation on the existing pool](SESSIONS.md#migrate-one-gorm-operation). Run both implementations on separate copies of the same fixture. Compare returned values and inspect the stored rows through `database/sql` before switching callers.

| Check | Fixture | What to verify |
| --- | --- | --- |
| Record identity | Two adjacent keys and an assigned ID | Update one record, delete it, and verify the neighbor is unchanged. Check [how the table supplies its key](#assigned-keys-and-tables-without-primary-keys). |
| Relationships | A parent with several children and one with none | Compare child IDs, ordering and page boundaries. [Declare missing relationships](#relationships) when the database has no foreign keys. |
| [Field storage](docs/models.md#field-storage) | A value written by the previous app, a NULL and an empty value | Read each value, update one field and check that the previous reader can decode the new bytes. Compare decoded values when encryption uses a random nonce. |
| Transactions | A write followed by a deliberate error | Read the change through the transaction, then check the original row through the pool after rollback. Retry the operation and verify it applied once. |
| [Named SQL](docs/sql.md#write-queries-in-sql) | A join with an unmatched row and a nullable column | Generate against every supported database, call the method and compare the result with the original query. |

For performance comparisons, keep the driver, schema, indexes, data and transaction boundaries the same. If a migration also changes the driver, measure that change separately. The [benchmark guide](benchmarks/README.md) separates client work from database execution.

#### Upgrade from v0.12.0

Run `go get goforj.dev/orm@v0.14.0`. Existing Boolean filters, generated bindings and `ormgen` still work.

#### Upgrade from v0.11.3

Run `go get goforj.dev/orm@v0.14.0`. Keep your generated bindings, schema and connection settings. Filtered counts can reuse SQL text. Existing `Eq(value)` filters still bind parameters.

#### Upgrade from v0.11.2

Run `go get goforj.dev/orm@v0.14.0`. Keep your generated bindings, schema and connection settings. Typed reports with plain scalar fields reuse scan destinations. Single-row inserts with assigned keys can reuse SQL, and updates and deletes copy less query state.

#### Upgrade from v0.11.1

Run `go get goforj.dev/orm@v0.14.0`. Keep your generated bindings, schema and connection settings. When several parents share an inverse relationship, SQL traces can show fewer placeholders for repeated built-in keys. A successful list query with no matches still returns a non-nil slice, now with zero capacity.

#### Upgrade from v0.11.0

Run `go get goforj.dev/orm@v0.14.0`. Keep your generated bindings, schema and connection settings. Generated queries can use less temporary storage when you look up, update or delete a row by primary key. Each query still binds its own values and applies the current policy.

#### Upgrade from v0.10.8

Run `go get goforj.dev/orm@v0.14.0`. Existing `Eq(value)` filters still bind parameters. Keep your generated bindings, schema and connection settings.

#### Upgrade from v0.10.7

Run `go get goforj.dev/orm@v0.14.0`. Generated queries can use less memory for a single equality filter or a single-field update. Keep your current generated bindings, schema and connection settings.

#### Upgrade from v0.10.6

Run `go get goforj.dev/orm@v0.14.0`. Batch inserts allocate less memory for PostgreSQL placeholders. On MySQL, MariaDB and SQLite, they reuse the first row’s placeholder text for subsequent rows. Each row still binds its own values. Keep your current generated bindings, schema and connection settings.

#### Upgrade from v0.10.5

Run `go get goforj.dev/orm@v0.14.0`. Boolean filters, counts and writes with several filters can allocate less memory. Keep your current generated bindings, schema and connection settings.

#### Upgrade from v0.10.4

Run `go get goforj.dev/orm@v0.14.0`. Single-row inserts and queries with two scalar filters allocate less often. Keep your current generated bindings, schema and connection settings.

#### Upgrade from v0.10.2 or v0.10.3

Run `go get goforj.dev/orm@v0.14.0`. MySQL and MariaDB sessions can reuse statements for repeated updates and deletes starting in v0.10.3 and single-row inserts with generated keys starting in v0.10.4. Reads and writes share the [same statement limits](SESSIONS.md#reuse-statements-across-requests). Use `db = db.WithoutAutomaticStatementReuse()` to leave preparation to the driver. Your schema and generated bindings can stay the same.

#### Upgrade from v0.10.1

Run `go get goforj.dev/orm@v0.14.0`. The ORM skips reflection for built-in scalar predicate arguments and uses less memory to group related rows. You can keep your generated bindings, schema and connection settings.

#### Upgrade from v0.10.0

Run `go get goforj.dev/orm@v0.14.0`. Generated queries can reuse SQL text for repeated lookups, counts, inserts, updates and deletes. Each call still applies your policies, binds the current values and runs the query. You can keep your existing bindings, database schema and connection settings.

#### Upgrade from v0.9.x

Run `go get goforj.dev/orm@v0.14.0`. Existing bindings and database schemas still work. On MySQL and MariaDB, repeated model reads and writes can now hold prepared statements between requests. Check your server's statement budget across connections and application instances. To keep the previous behavior, call `db = db.WithoutAutomaticStatementReuse()` at startup. [Explicit caches](SESSIONS.md#reuse-statements-across-requests) keep their existing capacity and lifetime.

#### Upgrade from v0.8.0

Run `go get goforj.dev/orm@v0.9.0`. You can keep your existing bindings and database schema. The runtime applies the query, update and relationship improvements automatically.

An [explicit statement cache](docs/writes.md#reuse-prepared-statements) is optional. If you enable it, pass the returned session to your services and close the cache after your workers stop. Measure repeated queries with your driver before adopting it.

#### Upgrade from v0.7.0

Run `go get goforj.dev/orm@v0.8.0`. Existing bindings still work. To [generate methods from SQL](docs/sql.md#write-queries-in-sql), install `goforj.dev/orm/cmd/ormgen@v0.6.1` with `go install` and put [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) on your path.

Before you upgrade the generator, check for existing `.sql` files that share a model's filename and contain `-- name:` statements. Native sync now treats those as model methods. Move unrelated statements to another file or directory. Standalone reports opt in with `-- orm:queries` on the first line.

Run `ormgen sync -native -diff -dir internal/models` with your package path and database settings. Review the generated methods before you run the command without `-diff`. Commit the SQL and generated Go files together. Only generation needs the sqlc binary.

#### Upgrade from v0.6.0

Run `go get goforj.dev/orm@v0.7.0`. Existing bindings work without regeneration. If you use positional literals for `orm.Config` or `orm.Model`, switch to named fields such as `orm.Config{Dialect: orm.SQLite}` before upgrading.

To [serialize](docs/models.md#store-structs-maps-and-slices), [compress or encrypt fields](docs/models.md#compress-and-encrypt-fields), run `go install goforj.dev/orm/cmd/ormgen@v0.5.0`. Declare the rules in the model's `Fields` method and run `ormgen sync` for that package. Check the column type and capacity, then migrate existing values and defaults before deploying the new bindings. The ORM does not rewrite existing rows on startup.

#### Upgrade from v0.5.0

Inside a transaction, `Raw` and `RawAs` now reuse the active transaction. Return query and scan errors from the transaction callback. To keep earlier changes when an optional operation fails, wrap that operation in a nested transaction. See the [v0.6.0 transaction example](https://github.com/goforj/orm/releases/tag/v0.6.0).

#### Upgrade from v0.4.1

Run `go get goforj.dev/orm@v0.5.0`. Keep `ormgen` at v0.4.0. Existing models need no regeneration or schema changes.

Use [`db.RawAs[Row]`](docs/sql.md#use-explicit-sql) to collect SQL results into a slice of structs. Give each result column a distinct name that matches a Go field. Keep `Raw` when you want to process rows as they arrive.

#### Upgrade from v0.4.0

Run `go get goforj.dev/orm@v0.5.0`. Keep `ormgen` at v0.4.0. Existing bindings work without regeneration or a schema migration.

- If only a pointer to your key type implements both `sql.Scanner` and `driver.Valuer`, pass decoded keys to predicates and policy constraints. Pass a plain driver value if you already encoded the key.
- [Sequence operations on each transaction](SESSIONS.md#own-the-transaction-in-goforj). Overlapping calls can now return `orm.ErrTxBusy`. Inside a nested transaction or hook, use the handle passed to that callback.

#### Upgrade from v0.3.0

Update the [runtime and generator](#generate-a-model-package). Existing bindings still work. To use the new [query test helpers](docs/testing.md#test-a-query), import `goforj.dev/orm/ormtest` in your test files. No database migration is required.

#### Upgrade from v0.2.0

Update the [runtime and generator](#generate-a-model-package). The Go minimum stays at 1.27 for native queries. Existing generated bindings still work. No database migration is required.

If you built `orm.Config` with positional values, switch to named fields such as `orm.Config{Dialect: orm.SQLite}` and preserve your existing options. The new `Logger` field changes the number of fields. Keyed configurations work unchanged.

[Statement logging](SESSIONS.md#log-sql-statements) is off by default. Use `Debug()` on one query or configure `Logger` before calling `Open`. Use placeholders for sensitive values because logged SQL includes literal text.

#### Upgrade from v0.1.0

The native runtime now requires Go 1.27 for generic methods. v0.1.0 required Go 1.25. The standalone generator still builds with Go 1.26. No database migration is needed.

Install the [runtime and generator](#generate-a-model-package). Skip `make:model` for existing tables. Upgrade any [optional modules](MODULES.md) separately.

Your existing `Monitor{}.Query(db)` and `Monitor{}.Columns()` calls still work. If you used the preview plural selectors, change `Monitors.Name` to `Monitors().Name` when you regenerate the bindings. To use `Monitors().Name`, add `//orm:columns` above the model if it is missing. With `ORM_DATABASE` set, preview the changes and regenerate the package.

```sh
ormgen sync -native -diff -dir internal/uptime
ormgen sync -native -dir internal/uptime
go mod tidy
ormgen sync -native -check -dir internal/uptime
go test ./...
```

You can migrate one query at a time. Both forms below use the same mapping and connection.

```go
// Existing query
rows, err := Monitor{}.Query(db).Where("enabled = ?", true).All(ctx)

// With the updated bindings
rows, err = db.Query[Monitor]().Filter(Monitors().Enabled.Eq(true)).All(ctx)
```

If a plural name conflicts with a declaration or import in the package, including its tests, sync warns and leaves that name alone. Use `Monitor{}.Columns().Enabled` in place of `Monitors().Enabled`. To roll back, restore the previous module versions, generated bindings, and callers together.

#### Migrate older imports and GORM bindings

If your code predates v0.1.0, replace the prefix `github.com/goforj/orm` with `goforj.dev/orm` in imports, module requirements, replacements, and generator commands. Keep suffixes such as `/plugins/gormbridge`. Update handwritten files before regenerating the bindings.

| Current code | Import and generation |
|---|---|
| Native queries on `*sql.DB` | Import `goforj.dev/orm` and run `sync` to refresh generated imports. |
| GoForj queries on `*gorm.DB` | Use `goforj.dev/orm/gorm` for the compatibility package. Keep `orm.` calls. Run `sync -model-queries` for query packages or `sync -store` for schema-generated stores. Rerun `go generate` for stores created with `-model`. |
| Preview queries on `*sql.DB` | Replace `github.com/goforj/orm/native` with `goforj.dev/orm` and `native.` with `orm.`. Move provider imports from `/native/plugins/` to `/plugins/`. Run `sync`. |

During local development, set `repo` to the absolute path of your ORM checkout. Require and replace the compatibility module separately with `go mod edit -require=goforj.dev/orm/gorm@v0.0.0 -replace="goforj.dev/orm/gorm=$repo/gorm"`. Remove obsolete module pins and replacements after migrating their callers. Run `go mod tidy` and test the application. No schema or data change is required.

Plain `sync` remembers an existing generated backend. If your build discards generated files, pin the mode in the generation command. To switch a GORM package to SQL, preview `ormgen sync -native -diff -dir internal/uptime`, then repeat without `-diff`. Move callers, relationship declarations and hooks together. Pass an ORM session to `Query` and check for `sql.ErrNoRows`. Restore the package and its callers together to roll back.

Outside a transaction, reuse the pool returned by `gormDB.DB()`. Inside a GORM transaction, [borrow the active transaction](SESSIONS.md#migrate-one-gorm-operation) with `gormbridge.Borrow(tx)`. Opening a new session on the pool would run queries outside the transaction.

Keep existing Go field names and JSON tags. Sync reads the column name before the first comma in a `db` tag. The database schema determines the primary key and how the database assigns it. Native generated integer IDs require an underlying `int64`. Caller-assigned keys also support narrower signed integers.

Use `db:"-"` for an application-only field. If another SQL reader needs a tag for a joined result, keep that tag and add `//orm:column -`. For example, the [existing model fixture](cmd/ormgen/testdata/existing/models.go) keeps the owner name out of the record table.

```go
OwnerName string `db:"owner_name" json:"owner_name,omitempty"` //orm:column -
```

Sync leaves `OwnerName` out of base-table reads, writes and column selectors. Your join reader can still populate it. Sync rejects either form of exclusion on `orm.DeletedAt` to preserve soft deletion.

When moving a model from GORM to native queries, replace `gorm.DeletedAt` with `orm.DeletedAt` from `goforj.dev/orm`. If your package declares `type RemovedAt = gorm.DeletedAt`, change the alias to `type RemovedAt = orm.DeletedAt`. The marker already accepts SQL NULL, so leave off the extra pointer. Check `row.DeletedAt != nil` in place of `row.DeletedAt.Valid`.

`ormgen make:model` uses pointers such as `*string`, `*int64`, `*bool` and `*time.Time` for nullable columns. Binary columns use `[]byte`. When replacing `null.String` with `*string`, use `&description` for a supplied string and `nil` for SQL NULL. A nil pointer writes SQL NULL and encodes as JSON `null` by default. A pointer to an empty string preserves `""` in both places. No extra package is required.

When decoding a partial JSON update into a fresh struct, both an omitted field and an explicit `null` leave the pointer nil. Track which fields were supplied and [select only those columns](#write-records) when you update the row.

Use `SetNull()` on a pointer field whose column accepts NULL. For both required and nullable columns, pass the value directly to `Set` and `Eq`. A required pointer to a named string or number keeps its text or arithmetic methods. When the generator finds a pointer encoder or cannot determine the underlying type, it keeps typed assignments and comparisons without assuming the stored value supports text or arithmetic operations. For binary columns, use `Set(nil)` for SQL NULL and `Set([]byte{})` for an empty value.

For a custom numeric type that changes units in `Value`, use `Set` with the new logical value. SQL addition works in stored units. When you regenerate, numeric fields with detected custom encoders lose numeric selector methods such as `Add`. The updated runtime also rejects increments from older generated selectors. To avoid overwriting a concurrent change, include the previous value in the update filter and check the affected row count.

For new custom types, define `Value` on `T` and `Scan` on `*T` so you can use logical values everywhere.

If only `*T` implements both `sql.Scanner` and `driver.Valuer` and the model field is a value of type `T`, direct inserts take the stored representation. For example, if `Scan` removes a prefix, insert `stored-a`. After success, `Insert` and `InsertMany` publish `a` for that field, just as a read would. Omitted defaults still require a read.

Use the decoded value `a` in typed filters, assignments, `Having`, key lookups and conflict operations such as `Upsert` and `FindOrCreate`. If you previously added the prefix yourself in those calls, remove it. You can reuse a loaded record in `Save` or a selected update without encoding its fields first. Conflict operations still require an unset generated ID.

The same rule applies to `Where`, `WhereIn`, `WhereNotIn` and `orm.Constraint.Value`. If `*Code` adds the prefix in `Value`, pass `Code("a")` to match `stored-a`. If you already have the stored key, pass the plain string `"stored-a"`. Passing `Code("stored-a")` adds the prefix again and can [select a different row](integration/encoded_predicate_test.go).

When you migrate a custom `driver.Valuer`, check how it treats a nil receiver. Model writes and updates bind nil pointers as SQL NULL without calling `Value`. If you need to store a sentinel, pass a present value that encodes it.

Run `ormgen sync -native -diff` before regenerating. If a nullable column maps to a plain value such as `string`, sync warns that reading NULL can fail. Use a pointer to distinguish a missing value from an empty one, or use a type that implements `sql.Scanner` and `driver.Valuer`. Add a `db` tag for imported scanner types. The [round-trip test](cmd/ormgen/testdata/existing/models_test.go) reads and writes both nullable values and a custom scanner. Test how your own scanners handle NULL, since sync cannot infer that behavior.

For a many-to-many relationship, use matching underlying key types on the pivot and both endpoints if you need generated membership edits. Sync can read a narrower signed pivot key into a wider owner key. It omits the edit method when writing back could truncate the key. For a direct child, `InsertRelated` returns `orm.ErrScope` if the supplied owner ID cannot fit the foreign key.

### Assigned keys and tables without primary keys

Sync checks how the database supplies primary keys. Leave a generated ID unset when inserting. For an assigned key, provide the value even when the schema declares a literal default. A composite key can include a `DATE` column represented by `time.Time`. The [round-trip tests](cmd/ormgen/testdata/native_keys_test.go) cover all three cases.

For a log with no primary key, run `ormgen make:model -table entries -dir internal/logs -append-only` followed by `ormgen sync -dir internal/logs`. The generator marks the type with `//orm:append-only`. Use the same directive above an existing struct.

```go
entries := db.Query[Entry]()
if err := entries.Insert(ctx, &entry); err != nil {
    return err
}
latest, err := entries.Where("source = ?", sourceID).
    OrderByDesc("recorded_at").First(ctx)
```

Use `Report`, `GroupBy`, or a column’s `From` method to report on entries without inventing a key. An append-only query has no identity lookup, update, or delete methods. A parent can load these rows with `HasMany`. Supply an explicit order before limiting each collection. If two timestamps match, either row can come first. Add a unique key in the database if the application needs to address one specific entry.

For a table that needs retention cleanup, opt in with `ormgen make:model -table entries -dir internal/logs -keyless` or put `//orm:keyless` above an existing model. Use a matching runtime and generator, then run `ormgen sync`. This mode generates column selectors and allows filtered deletion. For example, `entries.Filter(Entries.Source.Eq(sourceID)).Delete(ctx)` removes every visible match, including duplicates. An unfiltered delete fails. Neither mode allows a key lookup, an update, or an upsert.

### Relationships

[Monitor](dashboard/monitor.go), [Check](dashboard/check.go) and [Note](dashboard/note.go) live in separate files. Declare a relationship when the database lacks a foreign key or when a discriminator chooses the owner.

```go
func (Monitor) Relationships(r orm.Relationships) {
    r.HasMany(Check{}.MonitorID)
    r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

By default, the inverse of a polymorphic relationship uses the parent type name. When two kinds refer to the same parent type, give the second collection its own inverse field. Both directions check the stored kind.

```go
func (p Post) Relationships(r orm.Relations) {
    r.MorphMany(Comment{}.OwnerID, Comment{}.OwnerKind, "post", p.Comments)
    r.MorphMany(Comment{}.OwnerID, Comment{}.OwnerKind, "mention", p.Mentions, Comment{}.MentionedPost)
}
```

Run `ormgen sync` to add the fields. A comment with kind `"mention"` loads its owner through `WithMentionedPost()`. The ordinary `WithPost()` path leaves that comment’s `Post` field nil.

Use `HasOne` for a single child and `orm.Relations` for an explicit `BelongsTo`. The [catalog example](integration/catalog/account.go) combines an inferred nullable profile with a typed pivot.

```go
func (Account) Relationships(r orm.Relationships) {
    r.ManyToMany(Tag{}, Membership{}.AccountID, Membership{}.TagID)
}
```

If the join table has no primary key, mark the join model with `//orm:keyless`. Each endpoint still needs a primary key. Detaching a membership removes all matching links, including duplicates. Use a database uniqueness constraint on the pair to prevent duplicate links across concurrent writers.

The receiver tells you what `WithChecks` does. On `db.Query[Monitor]()`, it adds checks to the result. On `Monitor{}`, it describes a path you can filter or pass to another load. Neither method runs SQL until you execute the query.

Keep bidirectional paths in one package. Across domains, use scalar foreign keys and compose a join or subquery at the call site. [Fresh application test](scripts/test-native-app)

Generated paths share key mappings and fixed predicates. Each query keeps its own nested loads, filters, ordering and limits. Existing native bindings still work. To pick up the shared paths, update the runtime and generator together, then run `ormgen sync -dir internal/uptime` with your model directory.

## Read a graph

The examples use the checked-in dashboard and catalog packages, a caller-owned pool and a request context. Each snippet shows one operation. Handle its error before using the result.

```go
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite})
monitors := db.Query[dashboard.Monitor]()
active := monitors.Filter(dashboard.Monitors().Enabled.Eq(true))
page, total, err := active.Sort(dashboard.Monitors().ID.Desc()).Limit(32).
    WithChecks(dashboard.Check{}.WithNotes()).
    WithNotes().AllWithCount(ctx)
```

For a populated page with up to 500 monitors and 500 checks, this issues a count, one page read, one check read and two note reads. The two discriminator values keep monitor notes separate from check notes. For just the nested graph, omit the second `WithNotes` and call `All` for three reads. Empty parent sets stop early. Direct paths split after 500 parents. A many-to-many path reads links and then matching targets. Ordered pivots sort the full visible target set before trimming each collection in memory.

```go
down := dashboard.Monitor{}.WithChecks().Filter(dashboard.Checks().Status.Eq("down"))
rows, err := active.WhereHas(down).
    With(down.Sort(dashboard.Checks().ID.Desc()).Limit(1)).All(ctx)
```

`WhereHas` filters parents. `With` controls which children appear. A limited direct path uses a partitioned window with key tie breakers. `WithChecks()` loads only checks. Add nested paths as arguments. Reuse a base query by value. For models already in memory, call `monitors.WithChecks().Load(ctx, rows)` on an unfiltered root. Under a policy or soft deletion, Load checks the supplied identities. It cannot authenticate arbitrary scalar values supplied by the caller.

To show only failed checks that have notes, put `WhereHas` on the child path. Reuse the predicate to select monitors, load the matching checks or count them. Two notes on one check still count as one check.

```go
monitor := dashboard.Monitor{}
annotated := monitor.WithChecks().Filter(dashboard.Checks().Status.Eq("down")).
    WhereHas(dashboard.Check{}.WithNotes())
flagged, err := active.WhereHasAtLeast(annotated, 2).With(annotated).All(ctx)
```

Use `WithCount(annotated)` with a `ChecksCount` field to count the same checks. To also fetch notes, pass `annotated.With(dashboard.Check{}.WithNotes())` to the query’s `With` method. The original `annotated` path stays available for counts. A nested load by itself preserves checks without notes. Keep nested loads out of calculations.

Use `active.WhereMissing(annotated)` to find monitors with no such check. A missing or null reference also qualifies. Every nested path must match the same immediate child. Many-to-many filters count distinct visible targets. Keep ordering and limits on the separate load path.

A limit on a many-to-many path applies to each parent. The loader adds the target key to break ties. When the two link columns form the primary key and no record or operation hooks need the full results, the loader can stop scanning once every linked parent has a full page. Shared targets load their descendants once per group. A limit of zero clears the relationship without reading the links in this case.

Build each `WhereAny` branch from the same unpaged query. Conditions within a branch use AND. The outer filters and policy apply to the whole group.

```go
alerts := active.WhereAny(
    monitors.Filter(dashboard.Monitors().LastStatus.Eq("down")),
    monitors.Filter(dashboard.Monitors().LastStatus.Eq("slow"), dashboard.Monitors().OwnerID.IsNull()),
)
names, err := dashboard.Monitors().Name.From(alerts.Sort(dashboard.Monitors().Name.Asc())).Distinct(ctx)
```

Use `dashboard.Monitors().Name.From(alerts.Sort(dashboard.Monitors().ID.Asc())).First(ctx)` for one result. Both column and model queries return `sql.ErrNoRows` when `First` finds no rows. Specify an order when the choice matters. For a recycle bin, `accounts.OnlyDeleted().All(ctx)` keeps the tenant policy. Only a filtered `Restore` can write through that scope.

### Choose an aggregate

Use the smallest result that answers the question. Each terminal call runs one query.

| Need | Call | Result |
| --- | --- | --- |
| How many monitors match? | `active.Count(ctx)` | Row count |
| How many have an owner? | `dashboard.Monitors().OwnerID.From(active).Count(ctx)` | Non-null count |
| How many different owners? | `dashboard.Monitors().OwnerID.From(active).CountDistinct(ctx)` | Distinct non-null count |
| Highest failing check ID | `dashboard.Checks().ID.From(failed).Max(ctx)` | Nullable ID |
| Average account version | `catalog.Accounts().Version.From(accounts).Avg(ctx)` | Nullable floating-point mean |
| Sum of account versions | `catalog.Accounts().Version.From(accounts).Sum(ctx)` | Nullable total in the column's Go type |
| Failures per monitor | `failed.GroupBy(dashboard.Checks().MonitorID).Count(ctx)` | One group per monitor with failures |
| Monitors including those with no failures | `active.Report[Summary]().WithCount(down).All(ctx)` | One row per visible monitor |

Counts return zero when nothing matches. `Min`, `Max`, `Sum`, and `Avg` return nil when nothing contributes. Choose a [report](#combine-several-measures) for multiple measures in one statement. For scalar aggregates, apply filters before `From`. Ordering, pagination, eager loads, and row locks return an error.

### Filter and sort with Go fields

Start a typed query with `db.Query[dashboard.Monitor]()` and select columns with names such as `dashboard.Monitors().Name`. Each call returns a copy of the typed columns. You can use a column across transactions. Changes to a local copy leave later calls unchanged. Run `ormgen sync` with the matching runtime and generator to add these names to an existing package. If a plural is already in use or two models share it, sync warns and leaves the name alone. Use `dashboard.Monitor{}.Columns()` if the plural name is unavailable.

New models from `make:model` include `//orm:columns` unless a field already uses the name `Columns`. For handwritten models, place the directive above the struct and run `ormgen sync -native`. GORM compatibility bindings ignore the directive with a warning. See [Monitor](dashboard/monitor.go) and its [generated selectors](dashboard/queries_gen.go). Ordinary updates with a change struct work without this directive.

To find a monitor by name, apply the same database functions to the column and the search value. The driver receives the search value as a bound argument.

```go
name := dashboard.Monitors().Name.Trim().Lower()
matches, err := active.Filter(name.Matches(input)).
	Sort(dashboard.Monitors().OwnerID.Asc().NullsLast(), dashboard.Monitors().ID.Asc()).
	All(ctx)
```

Pass several conditions to `Filter` to require all of them. Start each alternative from the same unpaged query. `WhereAny` matches at least one alternative and `WhereNot` excludes the whole branch. Both preserve the session's visibility rules.

```go
monitors := db.Query[dashboard.Monitor]()
recent := monitors.Filter(dashboard.Monitors().ID.Gt(100), dashboard.Monitors().Enabled.Eq(true))
unassigned := monitors.Filter(dashboard.Monitors().OwnerID.IsNull())
public := monitors.Filter(dashboard.Monitors().Name.NotLike("internal-%"))

rows, err := public.WhereAny(recent, unassigned).
	Sort(dashboard.Monitors().ID.Desc()).Limit(32).All(ctx)
```

For a nullable ID, `dashboard.Monitors().OwnerID.Eq(7)` and `dashboard.Monitors().OwnerID.In(7, 9)` take numbers directly. Reads still return pointers so you can distinguish NULL from zero. Use `IsNull()` and `IsNotNull()` for SQL NULL checks.

Typed filters and `Set` capture nullable numbers, booleans, strings, timestamps and byte slices when you build the condition or assignment. You can reuse a variable after calling `dashboard.Monitors().OwnerID.Eq(owner)` or `dashboard.Monitors().OwnerID.Set(owner)`. Keep custom values that hold pointers or implement their own database conversions stable until execution.

Pass relationship paths by value, as in `monitors.With(down)`. If you pass `&down` and replace the path, the ORM rejects the changed path when it tries to load it.

Use `Filter(dashboard.Monitors().ID.Compare(orm.NE, dashboard.Monitors().OwnerID))` to compare mapped columns. Use plain columns for cursor pages and batches so the next cursor can read the sort keys from the model.

To trim each monitor name and show zero for a missing owner, keep the mapped field names in your result. `OrDefault` supplies a fallback without changing the stored row.

```go
type Label struct {
	Name    string
	OwnerID int64
}
rows, err := active.Report[Label]().
	Field(dashboard.Monitors().Name.Trim()).
	OrDefault(dashboard.Monitors().OwnerID, 0).
	All(ctx)
```

To return those values under different names, bind both expressions to the same sample. The query leaves the sample untouched.

```go
type Display struct {
	DisplayName  string
	DisplayOwner int64
}

var label Display
labels, err := active.Report(&label).
	Field(dashboard.Monitors().Name.Trim(), &label.DisplayName).
	OrDefault(dashboard.Monitors().OwnerID, 0, &label.DisplayOwner).
	All(ctx)
```

### Count failures on a page

Read the first 32 enabled monitors and count their failed checks in one statement. A monitor with no failures has a count of zero.

```go
type Summary struct {
	ID          int64
	Name        string
	ChecksCount int64
}

page := db.Query[dashboard.Monitor]().
	Filter(dashboard.Monitors().Enabled.Eq(true)).
	Sort(dashboard.Monitors().ID.Asc()).
	Limit(32)
failed := dashboard.Monitor{}.WithChecks().Filter(dashboard.Checks().Status.Eq("down"))
rows, err := page.Report[Summary]().WithCount(failed).All(ctx)
```

Use `WhereHas(failed)` to exclude monitors with no failures. Use `With(failed)` to load the matching children. Combine them when you need both behaviors. Use `WithChecks()` after `WhereHas(failed)` when the result must include successful checks too.

The ORM looks for `ChecksCount` first. You can choose a custom name when exactly one exported field has no matching model column and its type matches the aggregate. Here `Failures` is the only such field.

```go
type Health struct {
	Name     string
	Failures int64
}
health, err := page.Report[Health]().WithCount(failed).All(ctx)
```

For two custom counts like `Failures` and `Successes`, [bind each field explicitly](docs/queries.md#aggregate-and-rank). The ORM never assigns counts by field order. Regenerate older bindings with `ormgen sync -native` to use inferred names.

For a plain projection, call `page.Report[Card]().All(ctx)` or `page.Report[Card]().First(ctx)`. Mark application-only fields with `db:"-"` to keep them out of `Report`, `InnerJoinAs` and `LeftJoinAs`. This also skips fields that share a name with a stored column. The released `ProjectWith` and `JoinAs` functions still consider all exported fields.

Root fields match mapped columns without regard to case or underscores. For example, `LastStatus` selects `last_status`. A computed `Field` can reuse the mapped name. Unknown fields, duplicate destinations and relationship calculations that replace a mapped column return an error. An index on `checks(monitor_id, status)` supports this lookup.

Use `page.Report[Alert]().WithExists(failed)` with a `ChecksExists bool` field. For a child value, pass its column to `WithSum`, `WithAvg`, `WithMin` or `WithMax`. For example, `page.Report[Latest]().WithMax(failed, dashboard.Checks().ID)` fills `ChecksMaxID *int64`. A monitor without failures gets nil. Include the column name to distinguish two maxima on the same path. A single maximum can use the shorter `ChecksMax` field. Declaring both names for the same result is ambiguous. Apply ordering and pagination to the root. A calculation accepts filtered relationships and rejects child ordering, limits and nested loads. The [report tests](integration/report_test.go) cover scoped pivots and polymorphic owners.

### Group checks by monitor

Use `failed.Count(ctx)` for one total or `failed.GroupBy(dashboard.Checks().MonitorID).Count(ctx)` for a count per monitor. To rank monitors by failures, filter the checks first. Applying the limit to a page of monitors before counting could exclude the monitor with the most failures.

```go
failed := db.Query[dashboard.Check]().Filter(dashboard.Checks().Status.Eq("down"))
rows, err := failed.GroupBy(dashboard.Checks().MonitorID).
	HavingAtLeast(2).
	OrderByCountDesc().
	Limit(32).
	Count(ctx)
```

Each row holds the monitor ID in `row.Key.MonitorID` and the number of failures in `row.Count`. Ties sort by monitor ID. Only the grouping fields in `Key` are populated. Other fields keep their Go zero values.

Pass several columns to count distinct combinations. For example, `checks.GroupBy(dashboard.Checks().MonitorID, dashboard.Checks().Status).Count(ctx)` returns one count for each monitor and status. By default, groups sort by the columns in the order you pass them.

### Combine several measures

Return the failure count and highest failing check ID for each monitor.

```go
type FailureSummary struct {
    MonitorID int64
    Count     int64
    MaxID     int64
}

rows, err := failed.Report[FailureSummary]().
    GroupBy(dashboard.Checks().MonitorID).
    Count().
    Max(dashboard.Checks().ID).
    HavingAtLeast(2).
    OrderByCountDesc().
    Limit(32).
    All(ctx)
```

`Count()` selects `Count`. For a column measure, prefix the mapped name with the operation. For example, `CountDistinct(dashboard.Checks().Status)` selects `CountDistinctStatus`. The same field works for `CountDistinct(dashboard.Checks().Status.Trim().Lower())`. The database normalizes the values before counting. Reordering result fields does not change the mapping. For ties, `OrderByCountDesc()` uses the grouping keys in report order.

If an existing result uses custom names, pass the address of a sample. The sample supplies the field addresses and stays untouched.

```go
var r struct {
    MonitorID int64
    Total     int64
    LastID    *int64
}
rows, err := failed.Report(&r).GroupBy(dashboard.Checks().MonitorID).
    Count(&r.Total).
    MaxAs(dashboard.Checks().ID, &r.LastID).
    HavingAtLeast(2).
    OrderByCountDesc().
    All(ctx)
```

`SumAs`, `AvgAs`, `MinAs` and `MaxAs` check the destination type at compile time. Use a pointer or `sql.Null[T]` for an aggregate that can return SQL NULL. Averages use `float64`. Mark application-only fields with `db:"-"`.

### Join or group separate queries

For a mapped relationship, `WhereHas` already knows the keys. For two independent queries, `InQuery` matches compatible columns and keeps generated relationship methods available. Both queries must use the same session.

```go
checks := db.Query[dashboard.Check]().Filter(dashboard.Checks().Status.Eq("down"))
matching := active.Filter(dashboard.Monitors().ID.InQuery(checks, dashboard.Checks().MonitorID))
rows, err := matching.Sort(dashboard.Monitors().ID.Asc()).WithChecks().All(ctx)
```

Here the subquery selects monitors with at least one failure. The eager load returns all visible checks for those monitors. To return just the matches, pass a filtered path to `With`.

You can also use `InQuery` inside a relationship’s `Filter`. Build the subquery with the same session as the parent. Inside a transaction, build both queries with `tx`. You can reuse that path with `With`, `WhereHas`, and `WithCount`.

To read the complete models, use `active.Join(ctx, dashboard.Monitors().ID, checks, dashboard.Checks().MonitorID)`. Each matching pair contains the monitor in `Left` and the check in `Right`. A null key on either side produces no match.

Use `InnerJoinAs` when a report needs a few fields from each table. Both inputs can filter on columns omitted from the results. The join keys stay in SQL unless the result types include them.

```go
type Owner struct{ Name string }
type Failure struct{ Status string }

pairs, err := active.InnerJoinAs[Owner, Failure](
	ctx, dashboard.Monitors().ID, checks, dashboard.Checks().MonitorID,
)
if err != nil {
    return err
}
for _, pair := range pairs {
    fmt.Println(pair.Left.Name, pair.Right.Status)
}
```

Use `LeftJoinAs` to keep monitors without a matching check. Each match produces a pair. For an unmatched monitor, the right side receives SQL NULL in every field. Include a nullable check ID to distinguish a missing check from a check with a null status.

```go
type OptionalCheck struct {
    ID     *int64
    Status *string
}

pairs, err := active.LeftJoinAs[Owner, OptionalCheck](
	ctx, dashboard.Monitors().ID, checks, dashboard.Checks().MonitorID,
)
```

Joins and subqueries require the same session. Both inputs receive mandatory predicates. `RelatedAggregate` omits missing groups from its map. An empty `Aggregate` returns a nil pointer. Use `Project` with a typed destination binder for a partial row. The [driver tests](integration/read_test.go) exercise subqueries, windows, counts, pagination and cancellation.

```go
names, err := orm.Project(ctx, active, []string{"name"},
    func(name *string, dest []any) { dest[0] = name })
err = active.Sort(dashboard.Monitors().ID.Asc()).Each(ctx, consumeMonitor)
err = active.WithChecks().Batches(ctx, 100, consumePage)
text, parameterCount, err := active.Limit(20).Inspect(ctx)
```

`Each` holds a cursor through the callback. Avoid nested queries on the same connection. Use `Batches` for eager loads or callbacks that need the pool. It applies the offset once and records the last sort values before hooks and callbacks run. You can delete the rows you just processed without skipping the next batch. Use a transaction with suitable isolation if other writers can change the result set.

Use `Inspect` to see the parameterized root statement and its argument count.

### Choose a query shape

Start with a generated model query. `Filter` and `Sort` take typed selectors. Existing `Where` and `OrderBy` calls still accept their original strings. You can migrate one query at a time.

| What the application needs | GoForj path | Example |
| --- | --- | --- |
| A single row, a page, or a stream | `WhereID`, `First`, `All`, `AllWithCount`, `Each`, `Batches` | [Reads](integration/read_test.go) |
| Grouped conditions and composite keys | `Filter` for AND, `WhereAny` for OR, `WhereNot` for NOT, `WhereIDs` for whole keys | [Predicates](integration/filter_test.go) |
| Nested eager loads, missing children, or a minimum count | `With`, `WhereHas`, `WhereMissing`, `WhereHasAtLeast` | [Relationship filters](integration/relationship_filter_test.go) |
| Subquery membership, grouped reports, or ties at a page boundary | `InQuery`, `GroupBy`, `Having`, `Sort`, `Limit`, `Offset` | [Comparison with GORM](benchmarks/shapes_test.go) |
| Selected fields, a distinct column, or aggregates per parent | `Report`, `Distinct`, `WithCount`, `WithMax` | [Reports](integration/report_test.go) |
| Equality joins on two filtered inputs | `Join`, `InnerJoinAs`, `LeftJoinAs` | [Outer joins](integration/left_join_test.go) |
| Insert, ignore duplicates, replace conflicts, or retrieve the stored row | `InsertMany`, `InsertOrIgnore`, `Upsert`, `UpsertReturning`, `FindOrCreate` | [Conflicts](integration/conflict_batch_test.go) |
| Set zero values, increment counters, or edit different rows together | `Select`, `Update`, `UpdateOne`, `UpdateEach`, `AtVersion` | [Typed changes](integration/updates_test.go) |
| Row locks, savepoints, or a shared transaction | `ForUpdate`, `SkipLocked`, `NoWait`, nested `Transaction`, `BindTx` | [Sessions](SESSIONS.md) |

Use `checks.Report[MonitorStatus]().GroupBy(dashboard.Checks().MonitorID, dashboard.Checks().Status).All(ctx)` to get each distinct pair once. The result struct needs just `MonitorID` and `Status`. To count the pairs in one statement, see the [derived table example](docs/sql.md#use-explicit-sql).

For arbitrary join conditions, derived tables, unions, window functions or dialect-specific clauses, use an application-owned statement. [The window report](benchmarks/shapes_test.go) combines a common table expression, tuple membership and a window function with a typed Go result. It uses explicit SQL. `DB.Raw` rejects sessions with a policy, table router, resolver or shard. For scoped SQL, supply the visibility predicates and choose the connection explicitly. [Sharing a transaction with sqlc](SESSIONS.md#share-a-transaction-with-sqlc) shows how.

### Resume a page

Use `PageAfter` to fetch a page and find out whether more rows exist. Start with a positive limit and no offset. For the next page, pass the last monitor from the previous page with its sort fields unchanged.

```go
page := active.
	Sort(dashboard.Monitors().OwnerID.Asc().NullsLast(), dashboard.Monitors().ID.Desc()).
	WithChecks().
	Limit(25)
var last *dashboard.Monitor
for {
	monitors, more, err := page.PageAfter(ctx, last)
	if err != nil {
		return err
	}
	if more {
		cursor := monitors[len(monitors)-1]
		last = &cursor
	}
	if err := consumePage(monitors); err != nil || !more {
		return err
	}
}
```

Monitors without an owner come last. Monitors with the same owner appear in descending ID order. If you omit the primary key, the ORM adds it as a tie-breaker. Use plain mapped columns so the cursor can read each sort value from the previous row.

The query reads one extra row to detect another page. Only the visible rows load relationships and run model hooks. Use `page.AllAfter(ctx, last)` when you only need the rows. It respects the same limit. Keep the filters, ordering and database consistent between calls. The cursor predicate uses extra bind parameters for sort values. [Pagination tests](integration/cursor_test.go) cover nullable sort values, compound keys and changes between batches.

If a model implements `AfterFind` and you sort by a non-key column, `PageAfter` and `AllAfter` look up the previous row by key to recover the stored sort values. This adds one scoped read per continuation. If the row disappears or leaves the scope, the lookup returns `sql.ErrNoRows`. Keep the primary key unchanged in the hook. Use `Batches` when you need to delete rows as you process them.

## Write records

Choose defaulted columns for an insert and use a field assignment for a single change.

```go
monitor := dashboard.Monitor{Name: "edge"}
err := monitors.Defaults(dashboard.Monitors().Enabled, dashboard.Monitors().LastStatus).
	Insert(ctx, &monitor)
err = monitors.UpdateOne(ctx, monitor.ID, dashboard.Monitors().LastStatus.Set(""))
```

`Insert` includes explicit zero values. Only named defaulted columns may be omitted. On a table with a generated key, you can omit every writable column with a default. Reload to see database defaults. `Save` inserts when the generated ID is unset and otherwise replaces mutable fields on an existing row. A missing row returns `sql.ErrNoRows`.

Use `InsertReturning` to read the stored row on the writer before commit. The insert and reload share one physical table and one create event. The reload applies read policy and runs `AfterFind`.

```go
account, err := db.Query[catalog.Account]().Defaults(catalog.Accounts().Version).
    InsertReturning(ctx, catalog.Account{TenantID: 1, Name: "edge"})
```

Use `InsertRelated` to create a direct child. It checks the owner under read and write policy, fills the foreign key and enforces equality conditions such as the owner kind. Conflicting values fail. The owner and child share the owner's writer and transaction. A veto on `create_related` rolls back the child.

```go
check, err := monitors.InsertRelated(ctx, monitorID,
    dashboard.Monitor{}.WithChecks(), dashboard.Check{Status: "down"})
```

Use `UpdateOne` for a typed change to one key. It keeps earlier filters and returns `sql.ErrNoRows` for missing, filtered or hidden rows. An unchanged value succeeds. On MySQL this method locks the matching row with `SELECT ... FOR UPDATE` inside the writer transaction because the driver normally counts only changed rows.

Use `WhereIDs` with a slice of IDs or generated compound keys. Each compound key matches one complete pair. An empty ID list matches no rows. An empty `WhereNotIn` list leaves the query unchanged, so it cannot authorize a bulk update or delete by itself. In an `OR` group, an empty exclusion makes the whole group true. Other filters and the application's visibility policy still apply.

The same protection covers `WhereNot` around an `InQuery` with an explicit empty ID list, and `WhereMissing` on a path filtered by that list. Either can match every visible row. Add an independent restriction such as `WhereIDs(ids)` before an update or delete. A subquery that finds no rows at execution time still acts as a normal database filter.

To disable the selected monitors and clear their owners, choose the columns with `Select` and pass a regular model to `Update`.

```go
monitors := db.Query[dashboard.Monitor]()
n, err := monitors.WhereIDs(ids).
	Select(dashboard.Monitors().Enabled, dashboard.Monitors().OwnerID).
	Update(ctx, dashboard.Monitor{
		Enabled: false,
		OwnerID: nil,
	})
```

The database writes `false` and SQL `NULL` in one statement. Names and statuses stay intact. If you omit a selected field from the literal, Go supplies its zero value and the ORM writes it. Leave a column out of `Select` to preserve its stored value.

For an operation you reuse across queries, you can still define a change struct beside the model and run `ormgen sync -native`. See [MonitorStatusUpdate](dashboard/monitor.go).

For a pointer field, pass the underlying value to `Set`. When the column accepts NULL, use `SetNull()` to write SQL NULL. If you already have a pointer that may be nil, pass it through the selected model field as shown above.

```go
err := monitors.UpdateOne(ctx, id, dashboard.Monitors().OwnerID.Set(42))
// The monitor belongs to owner 42.
```

```go
err := monitors.UpdateOne(ctx, id, dashboard.Monitors().OwnerID.SetNull())
// The monitor has no owner.
```

For one field, pass a single assignment to `Update`. Combine assignments with `And` to update several fields in one statement. For a slice built at runtime, pass `orm.Changes(fields...)`.

```go
accounts := db.Query[catalog.Account]()
change := catalog.Accounts().Name.Set(name).And(catalog.Accounts().Version.Add(1))
n, err := accounts.WhereIDs(ids).Update(ctx, change)
```

The same change works with `UpdateOne` and `UpdateEach`. The ORM checks numeric columns, protected fields and visibility before writing. `Update` requires a filter and returns the driver's affected count. MySQL can return zero for unchanged rows.

For optimistic concurrency, pass the revision you read to `AtVersion`. A successful write increments it. A stale revision returns `orm.ErrConflict`.

```go
accounts := db.Query[catalog.Account]()
err := accounts.AtVersion(catalog.Accounts().Version, expected).
	UpdateOne(ctx, id, catalog.Accounts().Name.Set("renamed"))
n, err := accounts.WhereIDs(ids).Update(ctx, catalog.Accounts().Version.Add(1))
n, err = accounts.UpdateEach(ctx,
    accounts.Edit(a, catalog.Accounts().Name.Set("first")),
    accounts.Edit(b, catalog.Accounts().Name.Set("second")),
)
```

A stale, missing or invisible revision returns `orm.ErrConflict`. A failed revision check or missing key in a single-row update skips the success hook and rolls back database writes made by the before hook.

`UpdateEach` applies distinct edits in order inside one transaction. Duplicate keys and nil changes fail before execution. A missing key contributes zero to the affected count. To require every key to exist, call `UpdateOne` for each key inside a transaction and return the first error. For pessimistic locks, use `ForUpdate` in a PostgreSQL or MySQL transaction. SQLite rejects that lock.

```go
err := monitors.InsertMany(ctx, batch)
err = monitors.InsertManyWithoutIDs(ctx, imports)
err = accounts.Upsert(ctx, incoming, orm.Conflict{
    Columns: []string{"tenant_id", "name"}, Update: []string{"version"},
})
```

Use `InsertMany` when later writes need the generated IDs. The ORM fills the slice only after the operation succeeds. If an insert fails or a trigger skips a row, the whole batch rolls back. Caller-assigned string keys must be nonempty. Compound IDs use a generated key struct.

The ORM splits the input at 128 rows or the parameter budget, whichever comes first. Record hooks still run per row. For generated integer keys, the database determines how the ORM matches each ID to its input.

- SQLite uses one multi-row `INSERT ... RETURNING` for identical bindings or rows with a distinct integer or text field that the column preserves. The ORM matches that field even if the driver [returns rows in reverse order](integration/sqlite_keys_test.go). Ambiguous values use individual inserts.
- PostgreSQL uses one command per chunk. Identical bindings share a multi-row insert. For different inputs, each insert has its own result slot in a writable CTE. A [trigger can rewrite keys](integration/db_test.go) without changing which input receives each ID.
- MySQL and MariaDB can read back generated IDs even when several rows have the same values. See [MySQL batches with generated IDs](#mysql-batches-with-generated-ids) for the requirements.

If you only need to store the rows, `InsertManyWithoutIDs` groups them into multi-row statements and leaves their IDs unset. It rejects models with create hooks. [Compare both paths](benchmarks/README.md#compare-batch-inserts) on the same data.

Use `InsertOrIgnore` to keep the first row for each unique key. Omit the columns for an assigned primary key. The operation returns an error for a hidden conflict and rolls back earlier chunks if a later write fails.

```go
tags := db.Query[catalog.Tag]()
err := tags.InsertOrIgnore(ctx, []catalog.Tag{
    {ID: "urgent", TenantID: 1, Label: "Urgent"},
    {ID: "urgent", TenantID: 1, Label: "Priority"},
})
```

If the key was absent, the stored label is `Urgent`. The operation event counts inserted rows. SQLite and PostgreSQL batch unscoped inserts with a specific conflict target. Scoped tables require extra visibility checks.

Use `FindOrCreate` when the existing row should win. Here the database has a unique index on `(tenant_id, name)`. An existing account keeps its current version.

```go
accounts := db.Query[catalog.Account]()
saved, err := accounts.OnConflict(catalog.Accounts().TenantID, catalog.Accounts().Name).
	FindOrCreate(ctx, catalog.Account{
		TenantID: 1, Name: "edge", Version: 1,
	})
```

Pass an unfiltered query, non-null key values and an unset generated ID. The writer transaction checks both read and write policies and returns the stored row after `AfterFind`. A hidden or soft-deleted winner causes an error. Models with create or save hooks require an explicit insert. On MySQL, competing inserts can return a duplicate-key or deadlock error.

Use `UpsertReturning` when you need the stored row after an insert or replacement. The database must enforce a unique key on the conflict columns.

```go
write := accounts.OnConflict(catalog.Accounts().TenantID, catalog.Accounts().Name).
	Replace(catalog.Accounts().Version)
saved, err := write.UpsertReturning(ctx, catalog.Account{
	TenantID: 1, Name: "edge", Version: 2,
})
```

An existing account keeps its ID. A new account gets a generated ID. Both paths reload by the same conflict key on the writer before commit. A failed read policy check or `AfterFind` rolls back the write. As with `Upsert`, leave generated IDs unset and supply timestamps yourself if needed. Models with create or save hooks require an explicit insert.

Batch upserts apply input order without publishing IDs. PostgreSQL and SQLite guard the conflict update. MySQL validates a full unique index, reads the selected key under lock and updates or inserts. Concurrent collisions and deadlocks can return driver errors. The runtime never replays a transaction callback.

For a MySQL import, `tags.MySQLBatchConflicts().InsertOrIgnore(ctx, rows)` and `tags.MySQLBatchConflicts().Upsert(ctx, rows, conflict)` opt into duplicate-key statements. Only opt in after verifying the table has no insert or update triggers and the driver has `clientFoundRows` disabled. A no-op update can fire triggers and matched-row counts can include duplicates. The runtime checks the unique indexes on each call. It falls back to locked lookups unless the assigned primary key is the sole unique index, the target matches it in order, and neither policy nor soft deletion applies.

```go
links := account.EditTags(db)
err := links.Attach(ctx, "urgent")
err = links.Replace(ctx, "urgent", "billing")
err = links.Detach(ctx, "billing")
err = links.Clear(ctx)
key := catalog.MembershipKey{AccountID: account.ID, TagID: "urgent"}
link, err := db.Query[catalog.Membership]().ByID(ctx, key)
```

These are separate operations. Clearing the visible links makes a later lookup of one of those links return `sql.ErrNoRows`. Pivot edits check both endpoints and preserve hidden targets. Direct use of the pivot model needs its own table policy. [Visibility tests](integration/catalog_test.go)

### MySQL batches with generated IDs

Use `InsertMany` when you need the generated ID for each input. If you only need to store the rows, `InsertManyWithoutIDs` can batch them without checking trigger visibility.

MySQL reports the first generated ID for a multi-row insert. Suppose the first row gets ID `100000` and a trigger assigns `90001` to the eighth row. Counting up from the first ID would give that row `100007`. GoForj checks for triggers before it batches the write.

For 12 or more rows, the default writer can batch inserts on InnoDB with an auto-increment primary key and strict SQL mode. Rows can repeat the same values. Keep your existing permissions. The writer checks for direct grants on the database.

| Table | Grants the writer checks | If a grant is missing |
| --- | --- | --- |
| Connection-local temporary table | `SELECT` | One insert per row |
| Permanent table | `SELECT` and `TRIGGER` | One insert per row, even if the table has no triggers |

The writer also inserts rows individually for smaller batches, insert triggers, create hooks, and write policies. A failed metadata query stops the write and returns the error.

On MariaDB 10.5 and later, `InsertMany` uses `INSERT ... RETURNING` for eligible permanent tables. GoForj sorts the returned IDs before assigning them to inputs in order. In the example above, sorting would give the first row the eighth row's ID, `90001`. That's why the writer still checks for insert triggers even with `RETURNING`.

On MySQL and earlier MariaDB versions, the writer uses `LastInsertId()` to find the first generated ID, then reads the stored keys with `SELECT`. Both databases use this approach for temporary tables.

If a concurrent commit adds extra keys to the read on a permanent table, the writer rolls the chunk back to a savepoint and inserts the rows individually. The rollback can leave gaps in the ID sequence. Custom encoders run only once.

Keep strict SQL mode enabled on writer connections. Without it, `Upsert` and writes using `MySQLBatchConflicts()` can silently store zero for a `NULL` in a required integer column. On MariaDB, `EMPTY_STRING_IS_NULL` also turns empty strings into `NULL`.

In non-strict sessions, the default writer uses individual inserts for generated IDs. For `InsertManyWithoutIDs`, assigned keys, and append-only models, it checks the session mode when a value can bind as `NULL`.

If InnoDB reports a deadlock, stop using the transaction and return the error. The server rolls back the entire transaction, including work before a savepoint. [Retry the full transaction](SESSIONS.md#own-the-transaction-in-goforj) only if its side effects are safe to repeat.

The [MySQL tests](integration/mysql_test.go) check stored values, statement counts, concurrent commits, deadlocks, and rollback. [Measure batches on a shared table](benchmarks/README.md#measure-inserts-on-a-shared-table) to include the cost of metadata checks and key readback.

If you need every ID and network latency dominates, you can give `InsertMany` a dedicated writer pool. This example uses `github.com/go-sql-driver/mysql` v1.10.2. Open the pool once at startup and close it when the writer stops.

```go
cfg, err := mysql.ParseDSN(dsn)
if err != nil {
    return err
}
cfg.MultiStatements = true
cfg.InterpolateParams = true
connector, err := mysql.NewConnector(cfg)
if err != nil {
    return err
}
writer := sql.OpenDB(orm.MySQLBatchConnector(connector))
defer writer.Close()

db := orm.Open(writer, orm.Config{Dialect: orm.MySQL})
return db.Query[dashboard.Monitor]().InsertMany(ctx, batch)
```

Both driver settings apply to every command on this pool. Keep arbitrary SQL off it and pass values as arguments. The driver escapes parameters and permits multiple statements per command. Use transactions from this pool when calling `BindTx`. Code that inspects `Conn.Raw` or `DB.Driver` sees the wrapper.

For models with generated integer IDs and no create hooks, the connector groups up to 128 individual inserts in one command. It checks each statement's affected count and ID. A failed command or missing result rolls back the operation without publishing keys or retrying. Large values can exceed the driver's packet limit. Use smaller batches or the ordinary pool for those rows. Models with create hooks keep their per-row execution order. [MySQL tests](integration/mysql_test.go) cover sparse IDs, trigger-assigned keys and failures after the first group.

See [transactions, routing, hooks, telemetry and sqlc](SESSIONS.md) for application wiring and [module management](MODULES.md) for packaging.
