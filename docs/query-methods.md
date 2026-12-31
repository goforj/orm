# Choosing a query method

Start with `monitors := db.Query[dashboard.Monitor]()` and `m := dashboard.Monitors()`. Each filter returns a new query, so you can reuse `monitors` for the next operation.

- [Find a record](queries.md#find-one-or-many) with `monitors.ByID(ctx, id)`.
- [List matching rows](queries.md#combine-predicates) with `monitors.Filter(m.Enabled.Eq(true)).All(ctx)`.
- [Change one field](writes.md#update-selected-fields) with `monitors.UpdateOne(ctx, id, m.Enabled.Set(false))`.
- [Write the query in SQL](sql.md#when-does-the-query-run) when you need to control the statement. Start with a fresh model query and put the filters in SQL.

The model-first call `dashboard.Monitor{}.Query(db)` returns the same query type. For older code that uses mapped names, see [existing applications](#existing-applications).

## Read and filter

| Methods | When to use them |
| --- | --- |
| `ByID`, `First`, `All` | Fetch one key, the first match in your chosen order, or all matches. |
| `WhereID`, `WhereIDs` | Keep a key filter in the chain for later reads or writes. An empty slice matches no rows. |
| `Filter`, `WhereAny`, `WhereNot` | Combine typed predicates, allow alternative branches, or exclude a whole branch. |
| `Sort`, `Limit`, `Offset` | Order by typed fields and bound a page. Include a unique key to break ties. |
| `Count`, `Exists` | Count matching rows or stop at the first match. For a nullable field, use `dashboard.Monitors().OwnerID.From(q).Count(ctx)` to skip NULL. |
| `Report`, `GroupBy` | Choose a result struct for a projection or several aggregates. For counts per key, start with `q.GroupBy(dashboard.Checks().MonitorID).Count(ctx)`. |
| `AllWithCount`, `PageAfter`, `AllAfter` | Return a page with a total, a cursor page with a continuation flag, or just the next rows. |
| `Each`, `Batches` | Stream individual rows or close the cursor before processing each batch. |
| `Debug` | [Log SQL and timing](../SESSIONS.md#log-sql-statements) for this query and its eager loads. |
| `Inspect` | Examine SQL and parameter count without fetching rows. |

## Load and combine models

| Methods | When to use them |
| --- | --- |
| `WithChecks`, `WithNotes` | Load a generated relationship. These names depend on the model. Pass child paths to nest loads. |
| `With`, `Load` | Apply reusable paths during the query or load them onto rows you already have. |
| `WhereHas`, `WhereHasAtLeast`, `WhereMissing` | Filter parents by visible children. Loading children is a separate choice. |
| `Join`, `InnerJoinAs`, `LeftJoinAs` | Return whole model pairs, project selected fields on both sides, or retain unmatched left rows. Use nullable right fields for the last case. |

## Write and control concurrency

| Methods | When to use them |
| --- | --- |
| `Insert`, `InsertReturning`, `Defaults` | Insert by pointer, return the stored row, or let the database supply selected defaults. |
| `InsertMany`, `InsertManyWithoutIDs` | Insert a batch. Skip key readback only if you can also skip record callbacks. |
| `InsertRelated` | Create a child using a visible owner's key. |
| `OnConflict` | Choose the unique key with typed columns. Keep the existing row, ignore duplicates, or replace selected fields. |
| `Save` | Insert a new record or replace an existing one, including zero values. |
| `Select`, `Update` | Choose fields from a model, or pass typed assignments to a filtered update. A selected field omitted from the literal writes its zero value. |
| `UpdateOne`, `AtVersion` | Require a visible key. Add a revision check to reject stale writes. |
| `Edit`, `UpdateEach` | Apply different changes by key in one transaction. Use a single filtered update when every row gets the same change. |
| `Delete`, `DeleteRecord`, `OnlyDeleted`, `Restore` | Delete matching rows, invoke record callbacks, or inspect and restore soft-deleted rows. Restoration requires a model with a soft-delete column. |
| `ForUpdate`, `NoWait`, `SkipLocked` | Lock rows in a supported server transaction. Choose whether to wait, fail immediately, or skip locked rows. |
| `MySQLBatchConflicts` | Opt into the MySQL batch conflict strategy after checking the table's unique keys. |

## Existing applications

The following methods remain available to applications that use mapped names or the original write API. Prefer typed columns when writing new queries.

| Methods | Typed alternative |
| --- | --- |
| `Where`, `WhereIn`, `WhereNotIn` | Use `Filter` with column comparisons, `In`, or `NotIn`. Keep `Where` for supported expressions that need mapped names. |
| `OrderBy`, `OrderByDesc` | Use `Sort` with `Asc()` or `Desc()`. |
| `Add`, `UpdateColumn`, `UpdateByID` | Use a numeric column's `Add`, a column's `Set`, or a selected model update. Check affected-row requirements before switching to `UpdateOne`. |
| `CompareAndSwap` | Use `AtVersion(catalog.Accounts().Version, expected).UpdateOne(ctx, id, change)`. |
| `InsertWithDefaults` | Use `Defaults(catalog.Accounts().Version).Insert(ctx, &row)`. |
| `FindOrCreate`, `InsertOrIgnore`, `Upsert`, `UpsertMany` | Put the unique key on `OnConflict`. Use `Replace` to choose the columns an upsert can change. |
| `DeleteWhere` | Use `Delete` on the same filtered query. Both enforce the same scope. |
