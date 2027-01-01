# Test and Debug Queries

[Fixtures](#test-a-query) · [Query errors](#handle-query-errors) · [SQL logs](#see-which-sql-ran) · [Common problems](#diagnose-common-surprises) · [Query cost](#measure-query-cost)

## Test a Query

Import `goforj.dev/orm/ormtest` in your test file. With an empty test database and the monitors table in place, insert a fixture and look it up by its generated key.

```go
row := ormtest.Insert(t, db, dashboard.Monitor{Name: "edge", Enabled: true})
q := db.Query[dashboard.Monitor]()
ormtest.RequireExists(t, q.WhereID(row.ID))
got := ormtest.First(t, q.WhereID(row.ID))
if got.Name != row.Name {
	t.Fatalf("name = %q, want %q", got.Name, row.Name)
}
```

`First` fails the test if no row matches. Use `All` when an empty result is valid. To check a query without loading rows, use `RequireExists`, `RequireMissing` or `RequireCount`. A query error fails all three checks.

Inside a transaction, pass `tx` to `Insert` and build queries from `tx` to see uncommitted writes. The [transaction test](../integration/ormtest_test.go) checks that the inserted row disappears after rollback.

## Troubleshooting

### Handle Query Errors

Use `errors.Is(err, sql.ErrNoRows)` to recognize a missing result even when the error is wrapped. A filter, tenant policy, or soft delete can hide an existing row. Use `Exists` if you only need a yes or no.

| Result | What to check |
| --- | --- |
| `sql.ErrNoRows` from `ByID` or `First` | No visible row matched. Use `All` for a list where zero matches is a normal result. |
| `orm.ErrConflict` | The expected revision is no longer visible. [Reload the record](writes.md#defaults-and-concurrent-edits) before deciding whether to apply the change again. |
| `orm.ErrScope` | The operation violates a [visibility rule](../SESSIONS.md#enforce-visibility). Check the session, tenant, and values supplied by the application. |
| `orm.ErrTxBusy` | Operations overlap on one transaction handle. Use the innermost callback's `tx` and finish each operation before starting another. |
| `orm.ErrRecursion` | A [hook](writes.md#when-hooks-run) reentered its own operation on the same table. Check which query the hook calls. |

For duplicate keys, foreign keys, and lock failures, the optional [dberrors module](../plugins/dberrors/errors.go) classifies supported driver errors. It leaves retry decisions to your application.

### See Which SQL Ran

Use `Inspect(ctx)` to [preview the root statement](queries.md#combine-predicates) and count its arguments. To see the queries that actually run, add `Debug()` to the [enabled monitors query](../README.md#find-and-filter).

```go
logged, err := active.Debug().
	WithChecks().
	All(ctx)
```

With no logger configured, this call logs to standard error. The original `active` query stays quiet. Look for a monitor query followed by a batched check query when monitors match.

For application-wide logging, [configure a logger](../SESSIONS.md#log-sql-statements) with `ShowCaller` to include the file and line number. The example below shows a successful statement, a slow statement, and an error. Bound arguments are hidden by default. SQL literals remain visible.

![SQL logs with duration, row count, and caller location](assets/query-logging.svg)

To track queries across requests, [add tracing or metrics](../SESSIONS.md#add-telemetry) with the optional OpenTelemetry and Prometheus modules.

### Diagnose Common Surprises

| Symptom | Next step |
| --- | --- |
| A model has no `Query` method or a selector is missing | Check the literal `TableName()` method and `//orm:columns` directive. [Preview sync](models.md#preview-and-apply-the-changes) against the migrated database. |
| SQLite reports a missing table after you created it | Verify the database path. With `:memory:`, each connection has its own database. The [example](../integration/examples/quickstart/main.go) uses `pool.SetMaxOpenConns(1)`. |
| `named SQL cannot inherit filters` | Start from `db.Query[models.Account]()` and pass the inputs to [the SQL method](sql.md#add-a-join-to-a-model). Add the predicate to the SQL file. |
| `generated SQL field AccountSummary.Label conflicts with an existing method` | Give the result column a different alias, such as `AS account_label`. For an input, change the name in `sqlc.arg`. Run `ormgen sync` again. |
| `schema sync does not own` after upgrading model SQL | Check the generator version in your editor, CI and [managed build](sql.md#generate-on-save-with-goforj). Older versions refuse to overwrite the new bindings. Keep the generated file and use the same generator everywhere. |
| A write rejects a query that works for reads | Start with a fresh query. For a set update or delete, add a predicate. To change a page, select the IDs first and use `WhereIDs` without sorting, pagination, or eager loads. |
| A partial update skips model validation | [Check the callback scope](../SESSIONS.md#choose-callback-scope). Use `Save` with a complete record if the rule depends on record hooks. |
| An encoded field fails after deployment | Check the [field declaration](models.md#field-storage), generated bindings, configured providers, and stored format. Existing rows need a compatible decoder or a data migration. |

## Measure Query Cost

Use `Inspect` to check the root statement. Count relationship queries separately. For a nonempty page, `WithChecks()` batches the child lookup across parents. Large key sets can require several batches. Use `WhereHas` for a parent filter, a count projection for a number, and `With` for the child records themselves.

Run the [side-by-side checks](../benchmarks/shapes_test.go) and [report benchmarks](../benchmarks/report_test.go) on SQLite. The first command compares returned values. The second records elapsed time, bytes, and allocations for a 32-group report and a 32-row update.

```bash
go -C benchmarks test -run 'TestQueryShapes|TestQuerySemantics|TestWindowReport' -count=1 .
go -C benchmarks test -run '^$' -bench '^Benchmark(GroupedReport|SelectedUpdate)$' -benchmem -count=6 .
```

The report benchmark compares raw SQL, GORM, a narrow GoForj projection, and a GoForj model key. The update benchmark compares GoForj and GORM. Use [the benchmark guide](../benchmarks/README.md) to separate client overhead from server execution. Fewer allocations can still come with similar or higher execution time.
