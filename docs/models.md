# Generate a Model Package

Turn three SQLite tables into a Go package, then create and load a monitor by ID. Running the program twice leaves one row in the database.

[Install](#install-the-runtime-and-generator) · [Declare relationships](#declare-relationships) · [Run the program](#run-your-generated-models) · [Update a model](#keep-models-in-sync) · [Field storage](#field-storage)

Use Go 1.27 or newer and the `sqlite3` CLI. From the root of the [ORM checkout](https://github.com/goforj/orm), create a temporary module. Keep the same shell for the rest of the walkthrough.

```bash
repo="$PWD"
app=$(mktemp -d)
cd "$app"
go mod init example.com/app
export ORM_DATABASE="$app/monitor.sqlite"
sqlite3 "$ORM_DATABASE" < "$repo/dashboard/schema.sql"
```

If you already have tables, skip the temporary module. Start in your module root and set `ORM_DATABASE` to the SQLite file or connection string for your migrated development database.

## Install the Runtime and Generator

Install the runtime in your module and the generator on your machine.

```bash
go get goforj.dev/orm@v0.14.1
go install goforj.dev/orm/cmd/ormgen@v0.7.0
```

Add the Go binary directory to your `PATH` if needed. Run `ormgen -h` to see the available commands. The CLI and runtime have [separate versions](../MODULES.md).

## Start with Your Tables

Match the runtime dialect to the database you use for generation. For a [server connection](../GUIDE.md#generate-a-model-package), pass the driver flag to both `make:model` and `sync`.

| Database | Generator flag | Runtime dialect |
| --- | --- | --- |
| SQLite | `-driver sqlite` (default) | `orm.SQLite` |
| PostgreSQL | `-driver postgres` | `orm.Postgres` |
| MySQL or MariaDB | `-driver mysql` | `orm.MySQL` |

Create one Go model for each [example table](../dashboard/schema.sql). If your models already define a literal `TableName() string` method, skip `make:model` for those tables.

```bash
ormgen make:model -dir internal/monitoring/dashboard -table monitors
ormgen make:model -dir internal/monitoring/dashboard -table checks
ormgen make:model -dir internal/monitoring/dashboard -table notes
```

## Declare Relationships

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

When two kinds point to the same owner type, give the second relationship its own [inverse field](../GUIDE.md#relationships).

## Preview and Apply the Changes

Models created by `make:model` already include `//orm:columns`. For your own structs, add the directive above the struct and return a string literal from `TableName()`. See the [complete Monitor declaration](../dashboard/monitor.go). Ordinary result structs need neither.

From the module root, run the first command and review the diff. The second command writes the changes. If you are using the example module, keep `ORM_DATABASE` set for the program below.

```bash
ormgen sync -dir internal/monitoring/dashboard -diff
ormgen sync -dir internal/monitoring/dashboard
go mod tidy
ormgen sync -dir internal/monitoring/dashboard -check
```

Check [monitor.go](../dashboard/monitor.go) for the two relationship fields that sync adds.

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
```

Keep application fields and methods outside the markers. Sync owns the marked fields and one [queries_gen.go](../dashboard/queries_gen.go) per package. That file provides `Query`, `WithChecks`, and `WithNotes`. The next sync removes it if you delete the last model.

## Run Your Generated Models

In the example module, save the following [program](../testdata/nativeapp/firstquery/main.go) as `main.go`. It uses the unique index on `monitors.name` to find or create Checkout. The `ByID` call reads that monitor and loads its checks.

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

```bash
go get goforj.dev/sqlite@v1.0.1
go run .
# Checkout has 0 checks
go run .
# Checkout has 0 checks
```

If you use another module path, change the `example.com/app` prefix in the import. In a server, open the pool once at startup, pass `orm.DB` to the code that runs queries, and close the pool at shutdown.

Call `m := dashboard.Monitors()` wherever you build a query. The generated package initializes the column descriptors once. Each call returns a value copy you can use with any session. It opens no connections and needs no application cache.

## Keep Models in Sync

After a migration, update the Go fields you want to map. A model can omit database columns. For a renamed column, rename the Go field or add a trailing mapping comment such as `//orm:column display_name`. Preview the diff, run `ormgen sync`, and commit the model and generated changes together.

In CI, apply migrations to a test database and run `ormgen sync -dir internal/monitoring/dashboard -check` against it. The check reports stale bindings without editing files. See [assigned keys and tables without primary keys](../GUIDE.md#assigned-keys-and-tables-without-primary-keys) for schemas without an auto-generated ID.

## Field Storage

Declare how a field is stored in the model's `Fields` method. Your application reads and writes the original Go value. Run `ormgen sync` after changing a declaration. Use `ormgen sync -check` in CI to catch stale mappings.

### Compress and Encrypt Fields

The [Document model](../integration/catalog/document.go) keeps `Slug` searchable, compresses `Notes`, and encrypts `Secret`. It compresses `Body` before encryption.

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

Implement [Compression and Encryption](../storage.go) with concurrency-safe providers. Each method takes `[]byte` and returns `([]byte, error)`. Bound the decompressed size. The application owns keys and the stored format. To override a default, pass a package-level provider such as `f.Field(m.Secret).Encrypt(tenantCipher)`. Missing providers fail the operation.

If the generated rules disagree with the model, mapped reads and writes fail until you regenerate. Record hooks see logical values. Typed updates and bulk writes apply the same rules even when they skip record hooks.

- Map `string` to variable-length text such as `TEXT` for base64 output. Map `[]byte` to a binary column such as `BLOB` or PostgreSQL `BYTEA`. Both Go types accept pointers. SQL NULL bypasses both operations.
- Keep primary keys, relationship keys, filters, ordering and grouping on ordinary columns. You can still check an encoded column for NULL.
- Size columns for the encoded payload. Migrate existing rows and database defaults before enabling a rule. Raw SQL reads and writes the stored representation directly.

### Store Structs, Maps and Slices

Keep the Go types on the [Envelope model](../integration/catalog/envelope.go). The settings use a `Preferences` struct, metadata uses a `map[string]string`, and labels use a `[]string`. The optional backup uses a package-level XML codec.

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

Implement [Codec](../serialization.go) with `Marshal(any) ([]byte, error)` and `Unmarshal([]byte, any) error`. The [XML example](../integration/catalog/envelope.go) receives a `Preferences` value on writes and a fresh `*Preferences` on reads. Use the same Go type or its pointer in a custom codec projection. The [round-trip test](../integration/serialization_test.go) checks the stored bytes and typed updates.
