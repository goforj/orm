<!-- Generated from docs/readme.md.tmpl and executable example source by make generate. -->
<h1 align="center">GoForj ORM</h1>
<p align="center"><img src="docs/assets/logo.png" alt="GoForj ORM" width="250"></p>

Declare relationships on Go models and batch-load the paths a query needs. For a new model package, `ormgen sync` generates [native queries](native/README.md) that share a `database/sql` pool or transaction with SQL and sqlc. Neither the generator binary nor a native application needs GORM.

Existing packages keep their generated backend. The root module still provides the GORM API. Choose `sync -model-queries` for new GORM model methods or `sync -store` for the original store API. See [measurements and tradeoffs](native/RESULTS.md).

## Quick start

[Generate your models](native/README.md#generate-a-model-package) and pass your SQLite pool to `native.Open`. This query loads active monitors, their checks and the notes attached to both.

```go
db := native.Open(pool, native.Config{Dialect: native.SQLite})
monitors := dashboard.Monitor{}.Query(db)
active := monitors.Where("enabled = ?", true)
page, total, err := active.OrderByDesc("id").Limit(32).
    WithChecks(dashboard.Check{}.WithNotes()).
    WithNotes().AllWithCount(ctx)
```

Each result has ordinary Go fields. Iterate over `page[i].Checks` and `page[i].Checks[j].Notes` without issuing more queries. See the [dashboard models](native/dashboard) and [query examples](native/README.md#read-a-graph).

## GORM quick start

From the repository root, run `go run ./examples/quickstart`. The program creates a monitor and a check in SQLite and runs this query:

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

MySQL reports changed rows by default. A filtered `Update` can return zero for an existing row whose values already match. Set `clientFoundRows=true` in the MySQL DSN to count matched rows.

The quick start calls [`RecordCheck`](examples/dashboard/uptime/check.go) to insert each observation and update the monitor's status in one GORM transaction. Both model queries use the callback's `tx`. A failed status update rolls back the observation.

### Read a filtered page

Use `AllWithCount` when the page needs a total. Apply the offset and limit to the model query. The count covers every matching monitor, even when the requested page is empty.

```go
active := uptime.Monitor{}.Query(db).Where("enabled = ?", true).OrderBy("name")
rows, total, err := active.Offset(20).Limit(10).WithChecks().AllWithCount(ctx)
```

The count and the page use separate queries. For a nonempty page of ten monitors, a third query loads their checks. Use a transaction with suitable isolation if all reads need the same snapshot. [Executable offset example](examples/dashboard/dashboard.go)

For a next-page link, `PageAfter` reads one extra monitor to set `more`. It skips the count and loads checks only for the monitors it returns. Use a positive limit without an offset.

```go
page := active.Limit(10).WithChecks()
rows, more, err := page.PageAfter(ctx, nil)
if err != nil {
	return err
}
if more {
	last := &rows[len(rows)-1]
	rows, more, err = page.PageAfter(ctx, last)
	if err != nil {
		return err
	}
}
```

Keep the same filters and ordering across requests. The cursor uses the last visible row’s sort values and the primary key to resolve ties. Concurrent changes can move rows across the cursor. [Executable cursor example](examples/dashboard/pages_test.go)

`Count` and `Exists` query only matching root rows before pagination. `First` respects the page and returns `gorm.ErrRecordNotFound` when it is empty. For offset pages, a zero limit returns an empty page, a negative limit removes the cap, and a nonpositive offset starts at the first match.

### Coordinate concurrent workers

To claim a known job on SQLite, PostgreSQL, or MySQL, use a conditional update. Both workers may have seen the same ready row. Only the worker whose update changes its state owns the claim.

```go
n, err := uptime.Monitor{}.Query(db).
	WhereID(id).Where("last_status = ?", "ready").
	Update(ctx, uptime.MonitorStatusUpdate{LastStatus: "running"})
if err != nil {
	return err
}
if n == 1 {
	return process(ctx, id)
}
```

For PostgreSQL and MySQL queue consumers selecting the next available row, pass `tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})` to `Query` inside a transaction. Select and mark the job on that transaction before committing. An empty selection returns `gorm.ErrRecordNotFound`.

Pass `&sql.TxOptions{Isolation: sql.LevelRepeatableRead}` to GORM’s `Transaction` when a PostgreSQL or MySQL reader needs a stable snapshot. A nested `tx.Transaction` uses a savepoint with the default GORM configuration. Returning an error from the nested callback rolls back its changes. The outer callback can handle the error and commit its own work.

The transaction owner decides whether to replay the entire callback after a transient database error. Keep external side effects outside replayable work. The MySQL importer retries an InnoDB deadlock up to twice when it owns the transaction and returns the error to the owner when called inside an existing transaction.

Pass the request context to model and SQL operations. PostgreSQL and MySQL can interrupt a running SELECT. With the bundled SQLite driver, a long computation inside one `Rows.Next` call can continue past the deadline. Keep SQLite reads bounded when a prompt response to cancellation matters.

### Walk large result sets

`Batches` fetches the next page when the loop continues. The query adds the primary key to break ties in the requested order. Each page finishes loading its relationships and closes its SQL cursor before the loop body runs.

```go
active := uptime.Monitor{}.Query(db).Where("enabled = ?", true).OrderBy("name")
for monitors, err := range active.WithChecks().Batches(ctx, 100) {
	if err != nil {
		return err
	}
	if err := process(monitors); err != nil {
		return err
	}
}
```

When you already have the last model and only need the next rows, use `active.Limit(100).AllAfter(ctx, last)`. It reads up to 100 rows without checking for another page.

### Reuse a filter

Each `Where` call adds one parenthesized condition. Derive queries from the owner scope to keep the same restriction across reads and writes.

```go
owned := uptime.Monitor{}.Query(db).Where("owner_id = ?", ownerID)
alerts := owned.Where("name = ? OR last_status = ?", "API", "down")
late := db.Table("checks").Select("monitor_id").Where("status = ?", "late")

rows, err := alerts.Where("id IN (?)", late).All(ctx)
```

The subquery runs inside the root SELECT with its parameters bound. Reuse `alerts.Update(ctx, changes)` to update all matching monitors for that owner. `Where("id IN ?", ids)` matches zero records for an empty ID slice. Use `Where("owner_id IS NULL")` to select unassigned records.

A reusable scope can be an ordinary Go function. Accept the generated query so the caller keeps its owner filter and transaction.

```go
func alerts(q uptime.MonitorQuery, excluded []int64) uptime.MonitorQuery {
	return q.WhereIn("last_status", []string{"down", "late"}).
		WhereNotIn("id", excluded)
}
```

```go
owned := uptime.Monitor{}.Query(db).Where("owner_id = ?", ownerID)
rows, err := alerts(owned, excludedIDs).WithChecks().All(ctx)
```

`WhereIn` and `WhereNotIn` check the mapped column name and accept a slice. An empty inclusion matches nothing. An empty exclusion leaves the query unchanged and cannot authorize an unfiltered update or delete. Nonempty lists use SQL NULL semantics. In particular, a NULL in a `NOT IN` list can prevent every row from matching.

Use `Where("id BETWEEN ? AND ?", low, high)` for ranges and `Where("name LIKE ? OR last_status LIKE ?", pattern, pattern)` to group search terms. The [dashboard filter](examples/dashboard/dashboard.go) treats a nil status slice as an omitted filter and an explicitly empty slice as no matches.

### Filter by related records

Use the same typed paths for relationship filters and eager loads. The query below selects monitors with at least two failed checks and then loads only those failed checks.

```go
monitor := Monitor{}
failed := monitor.WithChecks().Where("status = ?", "down")
rows, err := monitor.Query(db).WhereHasAtLeast(failed, 2).With(failed).All(ctx)
```

Use `WhereHas(failed)` for one or more matches and `WhereMissing(failed)` for none. A nested path like `monitor.WithChecks(Check{}.WithNotes())` requires a check with a note. Each qualifying monitor occupies one slot in the page. The database evaluates the filter inside the root statement. Add `With` to retrieve records, and apply order and limit to that load.

For inverse filters such as `check.Query(db).WhereHas(check.WithMonitor())`, run `ormgen sync -model-queries` with the updated generator so SQL has the owner discriminator for polymorphic references. Earlier bindings continue to support eager loading.

Use a correlated subquery when several related rows can match one model. This query counts and pages monitors even when a monitor matches both tags.

```go
tagged := dashboard.TaggedMonitors(db, "production", "critical")
total, err := tagged.Count(ctx)
if err != nil {
	return err
}
page, err := tagged.OrderBy("name").Limit(20).All(ctx)
```

`TaggedMonitors` joins tags inside an `EXISTS` condition. Each monitor occupies one place in the outer query. For reports with one result per group, use the same GORM connection or transaction. The dashboard's `TagCounts` report uses a left join to include untagged monitors and a bound `HAVING` condition to select a minimum tag count. [Query and report implementation](examples/dashboard/tags.go)

### Query through another model

Start with the model you want back. For example, a ticket belongs to a project with an optional policy. To fetch only the policy, follow the path back to the ticket in `WhereHas`.

```go
policy := Policy{}
through := policy.WithProject(Project{}.WithTickets().Where("id = ?", ticketID))
row, err := policy.Query(db).WhereHas(through).First(ctx)
```

This takes one query. A missing policy returns `gorm.ErrRecordNotFound`. If you need the ticket and project too, use `Ticket{}.Query(db).WithProject(Project{}.WithPolicy()).ByID(ctx, ticketID)`. The loaded project has a nil `Policy` when no policy exists.

### Keep attributes on a join model

A label can belong to a project or ticket with the same numeric ID. The [label example](cmd/ormgen/testdata/labels/relationships.go) declares `MorphMany` on both owners and `HasMany` on the label. The assignment stores the owner kind, owner ID, label ID and priority.

```go
ticket := Ticket{}
byPriority := ticket.WithAssignments(Assignment{}.WithLabel()).OrderByDesc("priority")
tickets, err := ticket.Query(db).With(byPriority).All(ctx)
```

Each assignment exposes its own `Priority` and its related `Label`. To get each label used on a project's tickets just once, query from the label side.

```go
label := Label{}
viaTickets := label.WithAssignments(Assignment{}.WithTicket().Where("project_id = ?", projectID))
labels, err := label.Query(db).WhereHas(viaTickets).All(ctx)
```

The [generated app test](cmd/ormgen/testdata/labels/labels_test.go) also updates one assignment by its three-part key and uses `ByIDs` to resolve audit entries in a batch.

### Combine models from separate packages

The [dashboard](examples/dashboard/dashboard.go) imports both `uptime` and `accounts`. A monitor stores an optional owner ID, so neither model package imports the other. Both views use the same `monitorRows` function to collect owner IDs and attach users.

```go
rows, err := dashboard.Monitors(ctx, db, 20)
if err != nil {
	return err
}
groups, err := dashboard.FailuresByOwner(ctx, db, afterCheckID)
```

The page includes full check histories. The report groups enabled monitors by owner and shows each monitor’s latest failure after `afterCheckID`, even if a later check succeeded. Monitors with a missing or unassigned account share a group with a nil owner.

`accounts.User{}.Query(db).ByIDs(ctx, ids)` reads each distinct owner once per call. Pass the same transaction to both model queries when they need to see pending changes. The [report test](examples/dashboard/owners_test.go) loads 300 monitors with 300 distinct owners in four reads on PostgreSQL and MySQL. One selects monitors, two load checks, and one loads users. SQLite splits the users across two reads for a total of five.

To look up a subset of owners, pass the filter before `ByIDs`. Each batch applies the filter. The result map omits missing IDs and owners that did not match.

```go
owners, err := accounts.User{}.Query(db).Where("name LIKE ?", "North%").ByIDs(ctx, ids)
```

Use `WhereIDs(ids).All(ctx)` when you need a sorted slice or preloads. That query binds all IDs in one statement. Large raw SQL filters can exceed the database parameter limit with either approach.

### Summarize related records

Use `ProjectWith` to return a page of monitors and their summaries in one statement. Only the result struct needs the extra fields.

```go
type Summary struct {
    ID       int64
    Name     string
    Failures int64
    HasNotes bool
}

monitor := Monitor{}
page := monitor.Query(db).OrderBy("name").Limit(20)
failed := monitor.WithChecks().Where("status = ?", "down")
rows, err := orm.ProjectWith[Summary](ctx, page,
    failed.Count("Failures"),
    monitor.WithNotes().Exists("HasNotes"),
)
```

The last argument of each calculation names an exported Go result field. Sync does not generate these fields. The ORM checks the names before executing SQL. Each calculation adds a correlated subquery. `Count` and `Exists` return zero and false for empty groups. For `Sum`, `Avg`, `Min` and `Max`, pass the mapped child column first, as in `failed.Max("id", "LatestID")`, and use a nullable field such as `LatestID *int64`. MySQL cannot read the same temporary table twice in one statement.

If the page also needs the most recent check for each monitor, load it by the IDs from the authorized page. The following code continues the example above. It assumes higher check IDs correspond to newer checks.

```go
if err != nil {
	return err
}
monitors := make([]Monitor, len(rows))
for i, row := range rows {
	monitors[i].ID = row.ID
}
latest := monitor.WithChecks().OrderByDesc("id").Limit(1)
if err := monitor.Query(db).With(latest).Load(ctx, monitors); err != nil {
	return err
}
```

`monitors[i].Checks` belongs to `rows[i]` and can be empty. `Load` reads the checks without repeating the monitor query or its access filters. Keep the partial models read-only. To show the latest failure instead, start the ordering chain with `failed`. To find out whether the latest check failed, inspect its status after loading it.

When only a lookup by monitor ID is needed, return counts directly.

```go
monitor := Monitor{}
page := monitor.Query(db).OrderBy("name").Limit(20)
failed := monitor.WithChecks().Where("status = ?", "down")
counts, err := orm.RelatedCount(ctx, page, failed)
if err != nil {
	return err
}
failures := counts[monitorID]
```

Each call runs one statement and returns a map keyed by the root primary key. A monitor with no matches gets zero from `RelatedCount` and false from `RelatedExists`. Use `count, ok := counts[monitorID]` to distinguish zero from a monitor outside the page.

`RelatedSum`, `RelatedAvg`, `RelatedMin` and `RelatedMax` take a mapped child column. For example, `orm.RelatedMax[*int64](ctx, page, failed, "id")` returns a nil value for a monitor without failed checks. Use nullable types when a group can be empty or all its values can be NULL. Filter with `Where` or nested paths. Apply ordering and pagination to the root query.

### Run SQL reports and migrations

Pass the same `tx` to model queries, `tx.Exec`, and `tx.Raw(...).Scan(&rows)` when a report must see uncommitted changes. Bind values with placeholders. The tag audit groups memberships by monitor and scans the result into a slice of `TagCount`. [SQL and result type](examples/dashboard/tags.go)

Apply DDL with your existing migration tool. For a new scalar column, add the matching field to the application model, then run `ormgen sync -model-queries -dir ./internal` against the migrated schema. Sync refreshes the query bindings and discovers whether the database supplies a default. Handwritten model methods stay in the application file.

### Read selected columns

Define a result struct with the columns the endpoint displays. The query below selects `id` and `name`, orders the matches, and returns a slice of summaries.

```go
type MonitorSummary struct {
	ID   int64
	Name string
}

active := uptime.Monitor{}.Query(db).Where("enabled = ?", true)
summaries, err := orm.Project[MonitorSummary](ctx, active.OrderBy("name"))
```

Use `orm.Value[*int64](ctx, active, "owner_id")` to read the first owner ID. A missing monitor returns `gorm.ErrRecordNotFound`. An existing monitor with a NULL owner returns nil without an error. `Values` and `DistinctValues` return slices. `Sum`, `Avg`, `Min`, and `Max` use the filters before pagination. Use a nullable result type for an aggregate over an empty set.

### Map stored values

Schema discovery maps PostgreSQL and MySQL exact decimals to Go strings so reads preserve the stored precision. On SQLite, use a TEXT column when every decimal digit must round-trip. SQLite can convert numeric text in a NUMERIC column to floating point before the ORM reads it.

JSON columns also scaffold as strings. Decode them with `encoding/json` when you need their contents. A binary column scaffolds as `[]byte`: SQL NULL reads as nil, and a zero-length BLOB reads as an empty slice.

For an existing wire format, give the model field an application-defined type that implements `sql.Scanner` on its pointer receiver and `driver.Valuer` on its value receiver. Model reads and typed updates use those methods. [Length-prefixed binary example](cmd/ormgen/testdata/stringkeys/envelope.go)

### Soft deletion and recovery

To keep deleted rows, change one nullable timestamp field on the model from `*time.Time` to `orm.DeletedAt` and run `ormgen sync`. The field still holds an ordinary `*time.Time`. Existing non-NULL timestamps identify historical rows as soon as the new bindings are used.

```go
type Device struct {
	ID      int64
	Label   string
	Removed orm.DeletedAt
}
```

```go
devices := Device{}.Query(db)
if err := devices.Delete(ctx, id); err != nil {
	return err
}
archived, err := (Device{}).Query(db.Unscoped()).ByID(ctx, id)
if err != nil {
	return err
}
return devices.Restore(ctx, archived.ID)
```

Normal reads, counts, and preloads return active records. Passing GORM's `db.Unscoped()` includes historical records throughout the selected graph. A child with a deleted parent loads with a nil parent under the normal scope. Use `Where(...).DeleteWhere(ctx)` or `Where(...).RestoreWhere(ctx)` for a filtered batch and its affected count. Both operations use the caller's transaction. Models without the marker use physical deletion. Membership commands such as `Detach` and `Clear` operate directly on join rows. Use the join model’s `Delete` and `Restore` methods when the membership itself needs a deletion history.

### Check model hooks before switching from GORM

If `BeforeSave` encrypts a field or `AfterFind` decrypts it, keep those reads and writes on GORM structs until you have tested an equivalent transformation. GoForj writes mapped column values and scans fields directly. Switching the write alone could store plaintext.

| Operation | Registered GORM callbacks | GORM model methods |
|---|---|---|
| GORM `Create(&row)` and `First(&row)` | Create and query callbacks | Run on the struct |
| GoForj `Insert`, `InsertMany`, `InsertManyWithoutIDs` | Create callbacks receive mapped values | Skip create and save hooks |
| GoForj `ByID` and `All` | Row callbacks | Skip `AfterFind` |
| GoForj `InsertDirect` | Skip create callbacks | Skip create and save hooks |

The [lifecycle test](model_hooks_test.go) writes an attempt count of 2 through a GORM struct. Its save hook stores 20. GORM reads back 2 through the find hook. GoForj reads 20. Check the stored value as well as the returned model when porting a transformation.

Review timestamps, deletion and associations separately. Map timestamps explicitly or use database defaults. Use `orm.DeletedAt` for soft deletion. Save writes mapped scalars. Update membership separately in the same transaction.

### Insert a batch

For database-generated integer IDs, pass a slice of model values with unset IDs. On success, each element receives its database-generated ID.

```go
checks := []uptime.Check{
	{MonitorID: monitorID, Status: "up"},
	{MonitorID: monitorID, Status: "down"},
}
err := (uptime.Check{}).Query(db).InsertMany(ctx, checks)
```

A failed batch rolls back its writes and leaves the slice's IDs unchanged. Pass a transaction to `Query` to include the batch in a larger operation. Its IDs become durable when the outer transaction commits.

On MySQL, `InsertMany` reads each generated ID from its own insert. With the default connection pool, the batch can reuse one prepared statement for identical inserts. If you enable GORM's `PrepareStmt`, GORM manages the statements and can hold one per row until the outer transaction ends. Splitting the slice inside that transaction can still exhaust MySQL's `max_prepared_stmt_count`. Use separate transactions only when partial commits are acceptable.

For imports that only need confirmation, use `InsertManyWithoutIDs`. It writes multiple rows per statement on SQLite, PostgreSQL and MySQL and leaves the input slice untouched. Pass unset integer IDs or supply the assigned string or composite keys. Models with only database-generated columns use one default insert per row.

```go
err := (uptime.Check{}).Query(db).InsertManyWithoutIDs(ctx, checks)
```

The import rolls back if a statement fails or the database reports fewer affected rows than expected. Use `InsertMany` when the next step needs the generated IDs.

For high-volume imports, `InsertDirect` binds the same scalar columns directly through the SQL driver. It leaves generated IDs unset and rolls back the whole batch on failure.

```go
err := (uptime.Check{}).Query(db).InsertDirect(ctx, checks)
```

Pass a plain database or transaction. Direct inserts skip GORM create callbacks, scopes and SQL logging for the insert statements. Use `InsertManyWithoutIDs` if registered create callbacks on mapped values supply tenant IDs, enforce policy or write audit records. Database constraints and triggers still run.

### Update by IDs or condition

Declare a struct beside the model with the fields this operation writes. Name it after the model and end the name with `Update`. For example, in the uptime package:

```go
type MonitorStatusUpdate struct {
	LastStatus string
}
```

Run `ormgen sync` in model-query mode after changing the declaration. The generator checks the fields against the model and uses its existing column mappings. Embed a local struct by value to always include its columns.

```go
changes := uptime.MonitorStatusUpdate{LastStatus: ""}

affected, err := uptime.Monitor{}.Query(db).
	WhereIDs(monitorIDs).
	Update(ctx, changes)
```

This clears the status of the matching monitors in one SQL statement. Each included field is written, including zero, false, and nil. Fields absent from the struct keep their stored values. An empty ID slice affects zero rows. Chain `Where` calls to narrow the selection. An unfiltered update or a query with a limit, offset, ordering, or preloads returns an error.

To change a group of columns conditionally, embed a pointer to a local struct. A nil group leaves those columns untouched. A non-nil group writes every field in it. In this [monitor edit](examples/dashboard/uptime/monitor.go), the caller can change the status, the assignment or both.

```go
type Assignment struct {
    OwnerID *int64
    Enabled bool
}

type MonitorEditUpdate struct {
    *MonitorStatusUpdate
    *Assignment
}
```

```go
edit := uptime.MonitorEditUpdate{
    MonitorStatusUpdate: &uptime.MonitorStatusUpdate{LastStatus: status},
}
if retire {
    edit.Assignment = &uptime.Assignment{}
}
n, err := uptime.Monitor{}.Query(db).WhereID(id).Update(ctx, edit)
```

With `retire` set, this clears the owner to SQL NULL and disables the monitor. Otherwise both columns keep their stored values. A named pointer field such as `OwnerID` still writes NULL when nil. Only an embedded pointer controls omission. An edit with no selected columns returns an error. `UpdateEach` accepts different groups for each key.

Use `q.WhereID(id).Update(ctx, changes)` for a single key or `q.WhereIDs(ids).DeleteWhere(ctx)` to remove a set. Both selectors accept the model’s key type, including composite keys. They keep existing filters and use one statement, so the database parameter limit applies. `UpdateByID(ctx, id, values)` still accepts a map of column names to values and returns `gorm.ErrRecordNotFound` for a missing key.

Use `UpdateEach` when existing records need different values. A map ties each update to its primary key. The query still restricts which records can change.

```go
monitors := uptime.Monitor{}.Query(db).Where("owner_id = ?", ownerID)
affected, err := orm.UpdateEach(ctx, monitors, map[int64]uptime.MonitorStatusUpdate{
	12: {LastStatus: "up"},
	19: {LastStatus: "down"},
})
```

Missing and filtered keys are skipped. An empty map writes nothing. The ORM groups updates into bounded statements in one transaction and returns the driver's affected-row count. Use one canonical spelling per key, especially with case-insensitive indexes. Map iteration has no defined order. For ordered writes, loop over `WhereID(id).Update(ctx, change)` inside a transaction.

### Import by a unique key

Name the columns of a database unique constraint and the fields this importer owns. A match keeps the existing row ID and any columns outside the update list.

```go
conflict := orm.Conflict{
	Columns: []string{"source", "name"},
	Update:  []string{"revision"},
}
err := catalog.Query(db).UpsertMany(ctx, items, conflict)
```

Use `Upsert(ctx, item, conflict)` for one record. Omit `Update` to keep an existing row unchanged. To get the stored values from either outcome, call `catalog.Query(db).FindOrCreate(ctx, defaults, "source", "name")`. Imports leave caller values unchanged and apply the batch in one transaction. Use non-NULL conflict values. When targeting an assigned primary key, the schema must permit explicit ID inserts.

SQLite and PostgreSQL combine rows in bounded statements. Repeated keys apply in input order. On PostgreSQL, if one statement would update a target twice, the ORM rolls back that chunk to a savepoint and writes its rows individually. This can leave gaps in generated IDs. If statement-level triggers must run once per input row, call `Upsert` for each row inside a transaction.

MySQL checks the unique index and inserts each row individually. On a duplicate it updates only the requested key. If no row changes, a locking read distinguishes an unchanged or hidden match from an unrelated conflict. An unrelated unique violation still returns an error. A standalone import can retry an InnoDB deadlock up to twice. A caller-owned transaction must handle its own retry. [Concurrent import example](upsert_test.go)

If workers import the same feed in different orders, they can deadlock on overlapping keys. On MySQL or PostgreSQL, you can serialize those workers by locking the feed's existing source row first. Every writer for the feed must use the same source ID. Keep the lock and the import in one transaction.

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
	locked := tx.Clauses(clause.Locking{Strength: "UPDATE"})
	if _, err := source.Query(locked).ByID(ctx, sourceID); err != nil {
		return err
	}
	return catalog.Query(tx).UpsertMany(ctx, items, conflict)
})
```

This adds a read and makes other writers for that source wait. Set a deadline on `ctx` to bound the wait. Other sources can still compete for shared unique values. [Source lock and rollback test](import_lock_test.go)

For multi-row MySQL imports, the ORM can reuse one prepared insert and one prepared update on the current transaction. The statements close when the import returns. GORM callbacks still run for each write. In a callback, use the GORM connection interface for transaction work. A type assertion to `*sql.Tx` can fail because the ORM wraps the connection. Use `tx.DB()` to inspect the underlying pool.

### Save, change a column, or delete

Use `monitor.Query(db).Save(ctx, &monitor)` for a complete model. An unset integer ID inserts a row and receives the generated ID. An assigned ID updates every mapped non-key scalar, including zero values and NULLs. A missing ID returns `gorm.ErrRecordNotFound`. Related records keep their own write operations.

Use `Add` to change a counter in the database. A negative delta decrements the counter. A NULL stays NULL. To detect a stale write, include the expected version in the filter and check whether the statement changed one row.

```go
affected, err := counters.WhereID(id).Add(ctx, "attempts", 1)
```

`Add` accepts Go integer and floating-point fields, including pointers, and a signed integer delta. For other column types or expressions, use `UpdateColumn` with a value or bound GORM expression. Use `checks.Where("monitor_id = ?", id).DeleteWhere(ctx)` for a physical delete. These operations require an explicit condition, reject ordering, pagination and preloads, and return the driver's affected-row count. [Concurrent update and delete example](write_test.go)

## API

| Category | Functions |
| --- | --- |
| Model declarations | [BelongsTo](#belongsto), [HasMany and MorphMany](#hasmany-and-morphmany) |
| Model queries | [Query, Where, OrderBy, WithChecks and All](#gorm-quick-start) |

### Database defaults and generated columns

Use `InsertWithDefaults` to let a database default supply a value. A regular insert writes the supplied value, including zero. Sync discovers default expressions and generated columns from the database schema.

```go
quota := Quota{}
quotas := quota.Query(db)
err := quotas.InsertWithDefaults(ctx, &quota, "units")
```

Use `InsertReturning` when you need the assigned ID, defaults and computed fields together. For a quota with a default of 7 units and a generated column that doubles the units, the returned row contains 7 and 14.

```go
saved, err := quotas.InsertReturning(ctx, Quota{}, "units")
```

Omit the column argument to write the supplied units, including zero. The input stays unchanged. SQLite and PostgreSQL use `INSERT ... RETURNING`, which reports the inserted row before any later changes by an AFTER trigger. MySQL reads the row by key in the same transaction. A failed scan rolls back the insert. Inside a caller’s transaction the row remains provisional until commit.

Inserts, saves, and imports omit generated columns. An explicit update to a generated column returns an error.

### Primary keys

Scaffold maps a single-column primary key to `ID`, including natural keys with a different SQL name. For example, a device's `slug` can be a named Go string. Supply the key when inserting a new device.

```go
device := Device{ID: "edge-west", Label: "West"}
err := device.Query(db).Insert(ctx, &device)
```

PostgreSQL UUIDs use their string representation in Go. Use the same canonical spelling in related records because the loader groups keys by Go equality. Generated integer IDs retain their existing insert behavior.

For a composite primary key, sync generates a comparable Go key with one field per database column. Keep those fields on the ordinary model and use the key struct for a lookup or delete.

```go
key := MembershipKey{DeviceID: "edge-west", EventID: event.ID}
membership, err := Membership{}.Query(db).ByID(ctx, key)
```

All components participate in lookups, updates, deletes and the ordering of keyset pages. Composite join models can carry pivot data and connect scalar-key owners and targets. Each component must be non-null. Relationships pointing to a multi-column target need a separate query with its complete key.

### BelongsTo

When a device stores two user keys, give each role its own name on the device. The [device example](cmd/ormgen/testdata/owners/owners.go) uses the existing `created_by` column and a nullable `reviewer_id`.

```go
func (d Device) Relationships(r orm.Relations) {
    r.BelongsTo(User{}, d.CreatedBy, d.Creator)
    r.BelongsTo(User{}, d.ReviewerID)
}
```

Run `ormgen sync -model-queries` after adding the declaration. Sync generates `Creator *User` and `Reviewer *User` on `Device` and leaves `User` alone. The optional third argument names the field. By default, sync drops the trailing `ID` from the key name or uses the target type when the key has no such suffix.

```go
rows, err := Device{}.Query(db).WithCreator().WithReviewer().All(ctx)
```

A NULL reviewer key leaves `Reviewer` nil. Both models must live in the same package. A database foreign key is optional. Use `HasMany` or `HasOne` on the parent when you need both directions. Declare each key once. Switching to `BelongsTo` removes the generated reverse navigation on the next sync, so check its callers first. Existing `orm.Relationships` declarations still work. Use `orm.Relations` to mix them with `BelongsTo` in one method.

### HasMany and MorphMany

The monitor model declares its check history and its notes. Sync reads the field selectors and generates both navigation fields and typed query methods in the model package.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
	r.MorphMany(Note{}.OwnerID, Note{}.OwnerKind, "monitor")
}
```

To load a collection through a join model, declare the target and the two join fields in traversal order. For example, a user can follow other users without a database foreign key.

```go
func (u User) Relationships(r orm.Relationships) {
    r.ManyToMany(User{}, Follow{}.FollowerID, Follow{}.FollowedID, u.Following)
}
```

After sync, `User{}.Query(db).WithFollowing().All(ctx)` fills each user's `Following` slice. Pass child paths to `WithFollowing` to load another level in batches.

For a fixed depth, nest the selectors. This reads the user, the people they follow and the next level of connections.

```go
user, err := User{}.Query(db).WithFollowing(User{}.WithFollowing()).ByID(ctx, id)
```

For a variable depth, build the path in a loop. This example loads five hops.

```go
u := User{}
const depth = 5
path := u.WithFollowing()
for hop := 1; hop < depth; hop++ {
    path = u.WithFollowing(path)
}
user, err := u.Query(db).With(path).ByID(ctx, id)
```

A cycle can revisit a user at a later hop. Loading stops at the requested depth. Traversing the resulting slices runs no SQL. Keep the depth small when each user follows many people, since the number of connections can grow quickly.

Filter or sort a relationship on the selected path. This query keeps every monitor on the page and loads its failed checks, newest ID first.

```go
monitor := Monitor{}
failed := monitor.WithChecks().Where("status = ?", "down").OrderByDesc("id")
rows, err := monitor.Query(db).With(failed).Limit(20).All(ctx)
```

Nested paths accept the same modifiers. Requests that share a path combine its filters with AND and apply order columns in call order. An empty collection loads as an empty slice, and a filtered-out reference loads as nil.

Use `Limit` on a collection to cap the rows loaded for each owner. This query returns up to 100 monitors and their five most recent matching checks by ID.

```go
monitor := Monitor{}
recent := monitor.WithChecks().Where("status = ?", "down").OrderByDesc("id").Limit(5)
rows, err := monitor.Query(db).With(recent).Limit(100).All(ctx)
```

The database ranks matching rows separately for each owner. Primary keys break ties. Use `OrderBy("id").Limit(1)` for the first record or `OrderByDesc("id").Limit(1)` for the last. Both return a collection. A zero limit yields an empty collection, a negative limit removes the cap, and the last explicit limit on a shared path wins. Limits require a collection and a database with window functions.

To load checks after selecting and authorizing a page of monitors, pass the existing slice to `Load`. It reads the requested relationships in batches and skips the root query.

```go
err := (Monitor{}).Query(db).WithChecks(Check{}.WithNotes()).Load(ctx, monitors)
```

Use a fresh query on the same connection or transaction. Apply filters to the relationship, as in `monitor.WithChecks().Where("status = ?", "down")`. Each call replaces the selected fields, including previously loaded values. A failed read leaves the slice intact.

Use the persisted owner's ID to edit membership. Replacing a set keeps the join row and its metadata for each retained member.

```go
err := user.EditFollowing(db).Replace(ctx, alice.ID, bob.ID)
```

Use `Attach` to add IDs, `Detach` to remove specific IDs, or `Clear` to remove all links for that owner. Each edit runs in a transaction and accepts a caller-owned transaction. A missing owner or new target returns an error matching `gorm.ErrRecordNotFound`. New join rows use database defaults for extra columns. To supply required pivot data, insert the join model directly.

Run the generator from the checkout against an app's migrated SQLite database:

```sh
ORM_DATABASE=/path/to/app.db go run ./cmd/ormgen sync -model-queries -dir /path/to/app
```

For PostgreSQL or MySQL, set `ORM_DATABASE` to the DSN and pass `-driver postgres` or `-driver mysql` to both generator commands. Use `parseTime=true` in the MySQL DSN for timestamp fields. Each model package gets one `queries_gen.go`. Shared query execution lives in `github.com/goforj/orm`.

### Check generated bindings in CI

Preview the edits after applying migrations. This command uses Git to compare temporary copies of the changed files. It leaves your project untouched and works outside a Git repository.

```sh
ORM_DATABASE=/path/to/app.db go run ./cmd/ormgen sync -model-queries -diff -dir /path/to/app
```

Run without `-diff` to apply the edits. For CI, use `-check` to list paths without printing source code. Combine `-diff -check` to print the patch and fail on drift.

```sh
ORM_DATABASE=/path/to/app.db go run ./cmd/ormgen sync -model-queries -check -dir /path/to/app
```

The command exits successfully when the bindings match. On drift it lists the relative paths that a normal sync would create, rewrite or remove and exits with an error. When moving a model, check from a directory containing both its old and new locations so sync can remove the obsolete generated file.

### Migrate a repository from GORM tags or relationship YAML

Port one model query at a time against the existing schema. Keep `TableName()` and the stored primary key. For a nonconventional column, replace a tag such as `gorm:"column:probe_ref"` with an explicit mapping:

```go
MonitorID int64 //orm:column probe_ref
```

For a legacy YAML entry such as `1-many id->checks:probe_ref` under `monitors`, declare the same link on the owning model. Remove its old handwritten navigation field when sync takes ownership of that field.

```go
func (Monitor) Relationships(r orm.Relationships) {
	r.HasMany(Check{}.MonitorID)
}
```

During sync, review warnings on standard error for GORM hooks declared on a model or embedded through local types. The generator recognizes conventional `*gorm.DB` signatures. Check imported embeddings and type aliases manually. Warnings leave the patch on standard output unchanged.

Run sync and replace `db.Preload("Checks").Find(&monitors)` with `Monitor{}.Query(db).WithChecks().All(ctx)`. Compare the owner IDs and related IDs on existing records, including an owner with no children. For writes, also verify defaults, zero values, NULL, callbacks and rollback before switching callers. Keep tags required by remaining native GORM queries. Once every consumer of a YAML entry has migrated, remove the entry. Delete the YAML file and its generator configuration when the last consumer has moved.

### Inspect a query

Use `RootSQL` to preview the first SELECT that `All` will run. It returns the SQL template and bound arguments separately, using the current driver’s placeholders.

```go
q := uptime.Monitor{}.Query(db).
    Where("enabled = ?", true).
    OrderBy("name").Limit(20).WithChecks()

statement, args, err := q.RootSQL(ctx)
if err != nil {
    return err
}
fmt.Println(statement)
```

To inspect a plan on the same connection, pass the arguments to the underlying SQL pool or transaction. This step contacts the database.

```go
plan, err := pool.QueryContext(ctx, "EXPLAIN "+statement, args...)
if err != nil {
    return err
}
defer plan.Close()
```

The preview runs GORM row callbacks in dry-run mode. Have custom callbacks check `tx.DryRun` before recording a read. Keep bound arguments out of logs. Any SQL literals supplied by the application remain visible. The check preload depends on the monitor IDs returned by the first SELECT, so it only appears when the query runs.

### Diagnose a slow preload

Install the dashboard's `LogModelReads` callback once, when opening the pool, to record the SQL template and duration of each model SELECT. A monitor page with `WithChecks()` produces a root read and a batched check read. Look for the table in the slow entry and count the statements for the request. The callback passes the request context to `slog`, so an application handler can attach its trace ID. [Read logger](examples/dashboard/diagnostics.go)

Use placeholders for values. The callback reads the statement before interpolation and omits driver error text, which can contain field values. SQL literals written directly into a query remain visible. Configure GORM’s own logger separately if it also writes to your logs.

The SQL timer ends when the driver returns the cursor. For time spent scanning and attaching records, capture a Go execution trace with `go test -trace trace.out` and inspect it with `go tool trace trace.out`. Model preloads appear as regions such as `orm.preload monitors.Checks`. Nested regions show how much of a parent preload was spent loading its descendants.

Use `errors.Is(err, gorm.ErrRecordNotFound)` for missing records. Open GORM with `TranslateError: true` to match unique constraint failures with `gorm.ErrDuplicatedKey`. A deadline while waiting for the pool matches `context.DeadlineExceeded`. A closed dedicated SQL connection returns `sql.ErrConnDone`. Other connection failures retain their driver-specific errors. Inspect `pool.Stats()` on the pool from `db.DB()`: a rising `WaitCount` with all connections in use points to pool contention. [Three-driver diagnostics contract](examples/dashboard/diagnostics_test.go)

## Compatibility

GoForj ORM is a development preview for Go 1.25 and later. CI exercises Go 1.25.x and the current stable Go release. Run the generator from your application module to use the version selected in its go.mod.

```sh
go run -mod=mod github.com/goforj/orm/cmd/ormgen sync -model-queries -dir ./internal
```

| Engine tested | Go driver | Local contract |
| --- | --- | --- |
| SQLite 3.41.2 | `github.com/glebarez/sqlite` v1.11.0 | `make test-race` |
| PostgreSQL 16.16 | `gorm.io/driver/postgres` v1.6.3 | `make test-postgres` |
| MySQL 8.4.13 | `gorm.io/driver/mysql` v1.6.0 | `make test-mysql` |

The module uses GORM v1.31.2. Existing generated queries can pick up shared runtime methods when the module is upgraded. Run sync after changing the model, its relationships or its schema and use `-check` in CI. A full GoForj demo app generated at framework commit `699f3e8` built with the downloaded ORM module. Its registry transaction test passed after a rerender. A separate pinned fixture also checks the experimental renderer change that omits the starter relationship YAML. [Framework integration fixture](scripts/test-forj) · [Benchmark comparisons](benchmarks/README.md)

## Examples and development

- [Model-first quick start](examples/quickstart/main.go)
- [Dashboard query with nested preloads](examples/dashboard/dashboard.go)
- [Transactional store example](examples/monitoring/main.go)

Run `make test`, `make vet`, and `make check-generated` from the checkout. Run `make test-postgres` and `make test-mysql` with Docker for the PostgreSQL and MySQL contracts. The module requires Go 1.25 or later. Regeneration of the example schema uses the SQLite CLI.
