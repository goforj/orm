# Write Queries in SQL

[Model methods](#add-a-join-to-a-model) · [Custom results](#return-a-custom-result) · [Updates](#update-rows-with-named-parameters) · [Reports](#write-a-report-without-a-model) · [Generation](#generate-the-sql-methods)

Use `Filter` for a condition you build in Go and `Tagged` for a join you write in SQL. Both methods belong to `AccountQuery` and run on the same session. Both return `[]models.Account` when you call `All(ctx)`.

[Run this example](#generate-the-sql-methods) with Go 1.27. To edit the SQL, install sqlc v1.31.1 and ormgen v0.7.0. With [GoForj v0.64.0](#generate-on-save-with-goforj), call `accounts.Tagged(ctx, 7, "gold")` instead.

Tenant 7 has three accounts. Acme and Elm have the gold tag. Acme also has silver. Oak has no tags.

```go
accounts := db.Query[models.Account]()
a := models.Accounts()

all, err := accounts.
	Filter(a.TenantID.Eq(7)).
	All(ctx)
if err != nil {
	return err
}
fmt.Println(len(all), "accounts")
// 3 accounts

gold, err := accounts.
	Tagged(7, "gold").
	All(ctx)
if err != nil {
	return err
}
for _, account := range gold {
	fmt.Println(account.Name)
}
// Acme
// Elm
```

**Put the filters in the SQL.** Start with a fresh model query. Include tenant and soft-delete conditions, sorting, and limits in the statement. A call such as `accounts.Limit(1).Tagged(7, "gold").All(ctx)` returns an error because it would discard the limit. Sessions with policies, table routing, resolvers, or shards return `orm.ErrScope`.

To [log the statement](../SESSIONS.md#log-sql-statements), call `accounts.Debug().Tagged(7, "gold").All(ctx)`. Set `Debug` before `Tagged`. Once you supply the arguments, the only choices are `All(ctx)` and `First(ctx)`. For a preview, read [accounts.sql](../integration/examples/models/accounts.sql). The builder's `Inspect` method applies to queries assembled in Go.

Reading a complete account runs its `AfterFind` hook. [Embedded records](#return-both-sides-of-a-join) skip that hook. [Named writes](#update-rows-with-named-parameters) skip record save hooks.

## When Does the Query Run?

| Statement | Go call | When it runs |
| --- | --- | --- |
| Model `SELECT :many` | `accounts.Tagged(7, "gold").All(ctx)` | On each `All(ctx)` or `First(ctx)` call |
| Model `SELECT :one` | `accounts.Summary(params).First(ctx)` | On `First(ctx)` only |
| Write | `accounts.Rename(ctx, params)` | Immediately |
| Statement starting with `WITH` | `report.Ranked(ctx)` | Immediately on the writer |
| Standalone report | `report.ByTag(ctx, 7)` | Immediately |

A common table expression can change rows. If you move a model read into a `WITH` statement, regenerate the method and pass `ctx` first, even when that particular query only reads.

On handwritten SQL, `First(ctx)` stops scanning after one row and leaves the statement unchanged. To limit the rows the database returns, write `ORDER BY` and `LIMIT 1` in the SQL. The `:one` annotation alone does not add a limit.

## Add a Join to a Model

[Account.TableName](../integration/examples/models/account.go) returns `"accounts"`. Put [accounts.sql](../integration/examples/models/accounts.sql) in the same package. Name the statement `Tagged` and use sqlc's `:many` annotation for a list.

```sql
-- name: Tagged :many
SELECT a.*
FROM accounts AS a
JOIN memberships AS m ON m.account_id = a.id
JOIN tags AS t ON t.id = m.tag_id
              AND t.tenant_id = a.tenant_id
WHERE a.tenant_id = ?
  AND t.label = ?
  AND a.deleted_at IS NULL
ORDER BY a.id;
```

[Generate the methods](#generate-the-sql-methods) and type `accounts.` in your editor. You'll find `Tagged` next to `Filter` and `ByID`. The join selects every mapped account column in binding order, so `All(ctx)` returns `[]models.Account`. An empty result gives you an empty slice from `All` or `sql.ErrNoRows` from `First`.

For a full model, select every mapped column from one table alias under its original name. Use `FROM accounts a` directly. Even a simple derived table like `FROM (SELECT * FROM accounts) a` can hide which row supplied each column. If `a.*` puts the primary key in the wrong position, copy the ordered column list from `ormgen sync`. It quotes identifiers for your database.

A `WITH` or `RETURNING` statement with the same columns in a different order keeps its existing projection type. Check the warning from `ormgen sync` for the column order that returns the model. Reordering those columns changes the Go result type when you regenerate.

When you join `accounts a` to `accounts b`, select `a.*` to return the first account. Mixing `a.id` with `b.name` could give you an account that saves someone else's name. To combine rows, give the second name a distinct alias, such as `b.name AS peer_name`. The [self-join examples](../cmd/ormgen/testdata/namedsql/person.sql) show both forms.

For `UNION`, `INTERSECT`, and `EXCEPT`, select the same model columns in the same order on both sides. In `accounts a LEFT JOIN memberships m`, every result has an account, so you can return `a.*`. A membership can be missing. Use `WHERE EXISTS` or `WHERE NOT EXISTS` to filter against another table while keeping the original columns.

Use a [custom result](#return-a-custom-result) for subtotals from `ROLLUP`, `CUBE`, or `GROUPING SETS`. A subtotal can keep a real ID while replacing a stored value with `NULL`. Keep MySQL and MariaDB executable comments out of full-model and embedded reads because the server can change the result shape.

Build `tagged := accounts.Tagged(7, "gold")` once and reuse it. Each call to `tagged.First(ctx)` or `tagged.All(ctx)` runs the SQL again. Generated reads copy nullable inputs and byte slices when you build the query, so you can reuse the original variable or buffer.

Readers can share a query built on a connection pool. Run a query bound inside `Prepared` or `Transaction` before its callback returns. It returns `sql.ErrTxDone` afterward. This also applies to a nested transaction. The parent query remains usable until its own callback returns.

## Return a Custom Result

Add a second statement to the same `accounts.sql`. The left joins keep accounts with no tags in the result.

```sql
-- name: Summary :one
SELECT a.id, a.name, COUNT(t.id) AS tag_count
FROM accounts AS a
LEFT JOIN memberships AS m ON m.account_id = a.id
LEFT JOIN tags AS t ON t.id = m.tag_id AND t.tenant_id = a.tenant_id
WHERE a.id = ? AND a.tenant_id = ? AND a.deleted_at IS NULL
GROUP BY a.id, a.name;
```

The query returns a name and a tag count alongside the ID. The generator puts those fields on [AccountSummary](../integration/examples/models/queries_gen.go) so callers can distinguish a summary from a complete account.

```go
type AccountSummary struct {
	ID       int64
	Name     string
	TagCount int64
}
```

Both IDs are integers. The generator uses a parameter struct when two inputs share a Go type, so you can see which value identifies the tenant. It also generates a parameter struct for any query with more than two inputs. A `:one` model SELECT exposes only `First(ctx)`.

```go
account, err := accounts.Tagged(7, "gold").First(ctx)
if err != nil {
	return err
}
summary, err := accounts.Summary(models.AccountSummaryParams{
	ID:       account.ID,
	TenantID: account.TenantID,
}).First(ctx)
if err != nil {
	return err
}
fmt.Println(summary.Name, "has", summary.TagCount, "tags")
// Acme has 2 tags
```

To turn a sentinel value into SQL NULL, cast the result of `NULLIF` so the generator knows which Go type to use. For example, `CAST(NULLIF(name, '') AS TEXT) AS display_name` gives you a `*string` on PostgreSQL and SQLite. Use `CHAR` for the cast on MySQL and MariaDB. An empty name becomes `nil`.

### Combine Rows with UNION

In [person.sql](../cmd/ormgen/testdata/namedsql/person.sql), the first row shows a person's name. The second shows another person's team name. What happens when that person has no team?

```sql
-- name: Directory :many
SELECT p.id, p.name AS display_name FROM fixture_people p WHERE p.id=sqlc.arg(person_id)
UNION ALL
SELECT q.id, t.title FROM fixture_people q LEFT JOIN fixture_teams t ON t.id=q.team_id WHERE q.id=sqlc.arg(other_id)
ORDER BY id;
```

`PersonDirectory.DisplayName` is a `*string`. Check it for `nil` before using the name. The [example application](../cmd/ormgen/testdata/namedsql/app_test.go) reads `"Ann"` for the first person and `nil` for the second. Replacing `t.title` with `NULL` also gives a pointer. Selecting a required name on both sides gives a `string`.

Each branch must return compatible types in the same positions. A calculation can produce NULL even when the source columns are required. Expect a pointer for calculations such as division. `COUNT(*)` and `COALESCE(name, '')` keep their required types. If every branch returns `NULL` for a column, cast one value to the intended type. For stored data, select the same model field in each branch so the generator can choose its decoder.

If `ormgen` cannot verify a field from a nested `UNION`, move the set operation to the outer query as in `Directory`. If you only need to test for a match, keep the set inside `WHERE EXISTS` and select the columns directly from the outer table.

## Filter by a Boolean

Declare `Published bool` on `Review` and use the column in the predicate.

```sql
-- name: Visible :many
SELECT * FROM fixture_reviews WHERE published=sqlc.arg(visible) ORDER BY id;
```

Call `reviews.Visible(true).All(ctx)` on all four databases. MySQL and MariaDB report a Boolean column as `TINYINT(1)`. For model SELECTs, the generator checks the original column against the Go field. An integer field stays numeric. Use `sqlc.narg` for a `*bool` argument, as in [ApprovedBy](../cmd/ormgen/testdata/namedsql/review.sql). To match a missing value, write `IS NULL`.

## Filter by Calendar Date

For a `DATE` column, pass a `time.Time` to the generated method. In [review.sql](../cmd/ormgen/testdata/namedsql/review.sql), `OnDay` selects reviews for one day.

```sql
-- name: OnDay :many
SELECT * FROM fixture_reviews WHERE day=sqlc.arg(day) ORDER BY id;
```

`reviews.OnDay(day).All(ctx)` binds the calendar date in the location of the supplied time. For example, January 1, 2026 at 00:30 in UTC+14 binds as `2026-01-01` even though it is still December 31 in UTC. Timestamp parameters keep their time of day.

Use `sqlc.narg(alternate)` for a nullable date. The [generated app](../cmd/ormgen/testdata/namedsql/app_test.go) passes a `*time.Time` to `reviews.ChangeDate(ctx, &day, 1)` and clears the date with `reviews.ChangeDate(ctx, nil, 1)`. To find rows with no date, use `IS NULL` in the SQL.

SQLite compares the stored text directly. Equality matches `2026-01-01` and misses `2026-01-01 12:00:00+00:00`. A model insert with the GoForj SQLite driver can store the second form. To read both forms, use a range that ends just before the next day.

```sql
-- name: During :many
SELECT * FROM fixture_reviews
WHERE day >= sqlc.arg(start_day) AND day < sqlc.arg(end_day) ORDER BY id;
```

Pass `ReviewDuringParams{StartDay: day, EndDay: day.AddDate(0, 0, 1)}` to `reviews.During` and call `All(ctx)`. This compares the date as stored, without converting it to another time zone.

To return just the date as a string, cast the column. Use `TEXT` on SQLite and PostgreSQL, or `CHAR` on MySQL and MariaDB.

```sql
-- name: DayLabel :one
SELECT CAST(day AS TEXT) AS day_label FROM fixture_reviews WHERE id=sqlc.arg(id);
```

`row, err := reviews.DayLabel(1).First(ctx)` gives you `row.DayLabel` as a `string`. The example stores `2026-01-01`. A partial `SELECT day` needs the cast even though the full model can scan a `DATE` into `time.Time`.

## Return Both Sides of a Join

Use `sqlc.embed` when the caller needs complete records from two tables. The [generated consumer test](../cmd/ormgen/named_sql_app_test.go) creates a person with a team and one without a team. It uses this statement from [person.sql](../cmd/ormgen/testdata/namedsql/person.sql). The test replaces the `fixture_` table prefix to isolate each run.

```sql
-- name: Details :many
SELECT sqlc.embed(p), sqlc.embed(t)
FROM fixture_people p
LEFT JOIN fixture_teams t ON t.id=p.team_id
ORDER BY p.id;
```

`people.Details().All(ctx)` returns a slice of `PersonDetails`. Each item has a `Person` and a `*Team`. Check `item.Team != nil` before reading its title. The ORM decodes the team's JSON labels and the person's custom field. This result is a projection, so it skips `AfterFind` on both embedded records. If you rely on that hook, select the complete model directly.

Both models must live in the query package and map every column of their tables. The generator matches embedded columns by name, even when the primary key comes second in the table. For the optional side of a `LEFT JOIN`, use `sqlc.embed(t)` to get a `*Team` field. A missing team yields `nil`. Selecting just `t.*` would leave a NULL key for `Team.ID`, so the generator flags that case before replacing your bindings.

If the team exists and its note is NULL, `item.Team.Note.Valid` is false. The ORM passes NULL to the field's `sql.Scanner` only when the team exists. Use ORM v0.14.1 or newer. In v0.14.0, reading that note returns an error.

For a smaller result, select individual columns and give duplicate names distinct aliases. The [TeamSecrets query](../cmd/ormgen/testdata/namedsql/person.sql) selects a compressed string through a left join. Its `Secret` field is a `*string`. A missing team gives you `nil`, while an empty secret gives you a pointer to `""`.

Stored slices and maps keep their types. For an imported Go type, the generator preserves the declared type because the model file does not describe its underlying representation. For example, [Team](../cmd/ormgen/testdata/namedsql/models.go) declares `Office *payload.Office`. `TeamSecrets` can return `nil` for a missing team and an office with `City: "Chicago"` for a match. Use `sqlc.embed(t)` if the caller needs to distinguish a missing team from a team with no office.

## Update Rows with Named Parameters

Pass `ctx` first to run a write immediately. Use `sqlc.arg` to name each input. The tenant and soft-delete predicates limit the update in [accounts.sql](../integration/examples/models/accounts.sql).

```sql
-- name: Rename :execrows
UPDATE accounts SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id) AND tenant_id = sqlc.arg(tenant_id)
    AND deleted_at IS NULL;
```

```go
changed, err := accounts.Rename(ctx, models.AccountRenameParams{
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

| Write annotation | Generated return values |
| --- | --- |
| `:one` | A row and an error. An empty result returns `sql.ErrNoRows`. |
| `:many` | A slice and an error. |
| `:exec` | An error. |
| `:execrows` | The driver's affected row count and an error. |

Use `:one` or `:many` with `RETURNING` on databases that support the statement. See the [SQLite version update](../integration/examples/models/accounts.sql) and [rollback checks](../integration/model_sql_test.go).

For transformed values, use direct column assignments and select the original columns. The generator uses field rules when sqlc identifies the source column and the model is in the same package. [ChangePayload](../cmd/ormgen/testdata/namedsql/person.sql) accepts a Go slice, runs the model codec, compresses the result, and encrypts it. The [consumer test](../cmd/ormgen/testdata/namedsql/app_test.go) checks the stored bytes and rolls back a second change.

SQL literals, computed expressions, and reports in a separate package work with the stored representation. Keep transformed fields out of predicates and sort keys. Named mutations do not invoke record save hooks.

## Read a Write Before Commit

Use the callback's `tx` for both calls. The SQL summary sees the new row before commit. Returning an error rolls back the insert. The [rollback test](../integration/model_sql_test.go) checks the database after the callback returns.

```go
return db.Transaction(ctx, func(tx orm.DB) error {
	accounts := tx.Query[models.Account]()
	account := models.Account{TenantID: 7, Name: "New account"}
	if err := accounts.Insert(ctx, &account); err != nil {
		return err
	}
	summary, err := accounts.Summary(models.AccountSummaryParams{
		ID:       account.ID,
		TenantID: account.TenantID,
	}).First(ctx)
	if err != nil {
		return err
	}
	fmt.Println(summary.Name, "has", summary.TagCount, "tags")
	// New account has 0 tags
	return nil
})
```

## Write a Report without a Model

Which tags reach the most accounts? Start with [analytics/dashboard.sql](../integration/examples/analytics/dashboard.sql). Put `-- orm:queries` on the first line to opt in. The filename gives you `Dashboard` and the statement name gives you `ByTag`. Keep the marker off unrelated SQL files so they stay outside the report package.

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

The generated [DashboardQuery](../integration/examples/analytics/queries_gen.go) exposes `ByTag` without record methods such as `Insert` or `Delete`. Each row in the returned `[]analytics.DashboardByTag` has a `Label string` and an `Accounts int64`.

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

## Generate on Save with GoForj

In a [GoForj v0.64.0](https://github.com/goforj/goforj/releases/tag/v0.64.0) Project with a managed database build, install [sqlc v1.32.0](https://github.com/sqlc-dev/sqlc/releases/tag/v1.32.0) on your `PATH` and apply the migrations to the default development database. Start `forj dev` from the Project root. The CLI installs its pinned `ormgen` on first use.

Save the report above as `internal/analytics/dashboard.sql`. Before compiling, GoForj writes `internal/analytics/queries_gen.go`. Import the analytics package to call `db.Query[analytics.Dashboard]().ByTag(ctx, tenantID)`.

**Check the managed generator.** Run `forj --version` and `go list -m goforj.dev goforj.dev/orm` from the Project root. The CLI selects ormgen for `forj dev`. The App compiles `make:model` from the Project's `goforj.dev` dependency. Check `internal/ormtool.Version` at both revisions before regenerating. An older maker can refuse to update files marked `model SQL v2`.

GoForj v0.64.0 [pins ormgen v0.6.1](https://github.com/goforj/goforj/blob/v0.64.0/internal/ormtool/ormtool.go#L12). That generator looks for `account.sql` and takes `ctx` first. Installing another version on your `PATH` leaves the CLI pin unchanged. Try [the model example](#generate-the-sql-methods) separately until the managed build uses the same generator.

If you see `schema sync does not own`, check the header of `queries_gen.go`. A `model SQL v2` marker means a newer generator wrote it. Keep the file intact and use the same generator in development and CI. When you [regenerate model SQL](../GUIDE.md#regenerate-model-sql), change `accounts.Tagged(ctx, 7, "gold")` to `accounts.Tagged(7, "gold").All(ctx)`. Leave `ctx` first for statements starting with `WITH`.

If a statement fails, fix the SQL and save again. The last successful bindings stay in place. Restart `forj dev` after changing the schema outside the Project. Commit the SQL and generated Go files together so ordinary builds can use them without a database connection.

In a standalone Go module, [run ormgen directly](#generate-the-sql-methods). Use the explicit multi-driver command below when one report needs to run on several engines.

## Run One Report on SQLite and MySQL

If you test on SQLite and deploy on MySQL, keep one copy of `dashboard.sql` in `internal/analytics`. Install `ormgen` v0.7.0 and [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1). Set `ORM_DATABASE_SQLITE` to your migrated SQLite file and `ORM_DATABASE_MYSQL` to your migrated MySQL DSN.

```bash
ormgen sync -native -driver sqlite,mysql -dir internal/analytics
```

Both databases use the same call.

```go
rows, err := db.Query[analytics.Dashboard]().ByTag(ctx, tenantID)
```

The generator checks the SQL against both schemas and writes one `queries_gen.go`. It rejects differences in field names, nullability, or incompatible types. A signed integer paired with an unsigned integer uses `int64`. Reading a value above `math.MaxInt64` returns an error.

Use a separate package for standalone reports. Model packages still use one driver. For PostgreSQL, include `postgres` in the driver list, set `ORM_DATABASE_POSTGRES`, and use `sqlc.arg(tenant_id)` in place of `?`.

## Rank Rows in SQL

The [dashboard report](../cmd/ormgen/testdata/namedsql/dashboard.sql) uses a common table expression and a window function. The cast lets sqlc infer the rank type. This is the SQLite and PostgreSQL version. MySQL and MariaDB use `SIGNED` in the cast.

```sql
-- name: Ranked :many
WITH ranked AS (
    SELECT id, CAST(ROW_NUMBER() OVER (ORDER BY id DESC) AS INTEGER) AS pos
    FROM fixture_people
)
SELECT id, pos FROM ranked ORDER BY pos;
```

Call `db.Query[Dashboard]().Ranked(ctx)` from the same package. The ORM routes statements starting with `WITH` to the writer because a CTE can change rows.

## Generate the SQL Methods

Run the [executable walkthrough](../integration/named_sql_example_test.go) from this checkout with Go 1.27 or newer. The generated Go files are checked in, so running the example needs no sqlc installation.

```bash
go -C integration test -run '^Example_namedSQL$' -count=1 .
```

To edit the queries, install the `sqlite3` CLI and [sqlc v1.31.1](https://github.com/sqlc-dev/sqlc/releases/tag/v1.31.1) on your `PATH`. Run these commands from the repository root in a POSIX shell. They install ormgen v0.7.0 in a temporary directory and load the example schema into a temporary database.

```bash
(
	set -e
	work=$(mktemp -d)
	trap 'rm -f "$work/app.db" "$work/ormgen" && rmdir "$work"' EXIT
	export ORM_DATABASE="$work/app.db"
	sqlite3 "$ORM_DATABASE" < integration/catalog/schema.sql
	GOBIN="$work" go install goforj.dev/orm/cmd/ormgen@v0.7.0
	"$work/ormgen" sync -native -dir integration/examples
	"$work/ormgen" sync -native -dir integration/examples -check
)
```

`ormgen` reads the schema and asks sqlc to analyze the queries. You maintain the SQL and commit each package's `queries_gen.go`. You don't need a separate `sqlc.yaml` or a second client. Run `ormgen sync -native -check` in CI to catch stale methods, then run `go test ./...` to compile your callers and exercise the generated queries.

Use one SQL file per model. The generator checks for a matching Go model name first (`account.sql`), then an exact table name (`accounts.sql`). If both files define queries for `Account`, combine the statements in one file. A standalone group starts with `-- orm:queries`.

**Upgrading from ormgen v0.6.1.** Existing generated files still compile. Before regenerating, [review the changed calls](../GUIDE.md#regenerate-model-sql) and check for table-named SQL files in model packages. Model statements that begin with `SELECT` take `ctx` on `First` or `All`. Writes, statements starting with `WITH`, and standalone reports still take `ctx` first.

Generate against the database your app uses. Set `ORM_DATABASE` to the migrated database and choose `-driver sqlite`, `-driver postgres`, or `-driver mysql` (also for MariaDB). Use the current PostgreSQL schema or the selected MySQL database. Generated methods reject drivers outside the selected list. The generator does not translate SQL between dialects.

For each statement, choose one placeholder style. Use `sqlc.arg` for every parameter or use the database's own placeholders throughout. Mixing the two can change the binding order between sqlc versions. On SQLite and PostgreSQL, the generator rejects nonsequential parameter slots.

Attach SQL methods to a model with a primary key or use a SQL-only group. Use a cast when sqlc cannot infer a supported Go type. Generated SQL methods do not support arrays or expanding slice parameters.

For a one-off query, use [RawAs](#use-explicit-sql). If you already generate a separate sqlc client, [share its transaction](../SESSIONS.md#share-a-transaction-with-sqlc).

## Use Explicit SQL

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

## Queries That Need SQL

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
