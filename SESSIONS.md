# Sessions and application boundaries

## Share a transaction with sqlc

If you [generate SQL methods on your model](docs/sql.md#add-a-join-to-a-model), use `accounts := tx.Query[models.Account]()` inside the transaction. Calls to `accounts.Insert` and `accounts.Summary` share that transaction.

If you already generate a separate sqlc client with the `database/sql` target, pass the same `*sql.Tx` to both clients. This example writes through the ORM and reads through sqlc before the caller commits.

```go
tx, err := pool.BeginTx(ctx, nil)
if err != nil {
    return err
}
defer tx.Rollback()

models := db.BindTx(tx)
report := queries.WithTx(tx)
a := catalog.Account{TenantID: 1, Name: "edge"}
if err := models.Query[catalog.Account]().Insert(ctx, &a); err != nil {
    return err
}
summary, err := report.AccountSummary(ctx, reports.AccountSummaryParams{
    ID: a.ID, TenantID: a.TenantID,
})
if err != nil {
    return err
}
if summary.Name != a.Name {
    return errors.New("unexpected account")
}
return tx.Commit()
```

The [integration test](integration/sqlc_test.go) checks both directions, tenant isolation, commit and rollback. The [report SQL](integration/sqlc/reports.sql) contains its own tenant and deletion predicates. An ORM policy cannot rewrite statements sent by another client. The caller must open the borrowed transaction on the intended writer and shard. This example uses [sqlc WithTx](https://docs.sqlc.dev/en/latest/howto/transactions.html) and does not require a sqlc runtime dependency. To regenerate the fixture, run `sqlc generate` with sqlc v1.31.1 from `integration/sqlc`. The pgx-native sqlc target expects a different transaction type.

## Migrate one GORM operation

Import `goforj.dev/orm/plugins/gormbridge` in the application that still calls GORM. The bridge uses the application's driver. The root ORM module has no GORM dependency.

Keep the transaction in the existing service. Pass the transaction to `Borrow` before adding query conditions. Both writes below roll back if either fails.

```go
return legacy.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    db, err := gormbridge.Borrow(tx)
    if err != nil {
        return err
    }
    monitors := db.Query[dashboard.Monitor]()
    if err := monitors.UpdateOne(ctx, id, dashboard.Monitors().Enabled.Set(false)); err != nil {
        return err
    }
    return tx.Exec("DELETE FROM checks WHERE monitor_id = ?", id).Error
})
```

The [transaction tests](benchmarks/bridge_test.go) cover ordinary and prepared sessions. GORM retains ownership of the pool and transaction. Pass the request context to each native operation.

Only the connection transfers. Apply tenant predicates, scopes and callbacks explicitly on the native side. The bridge rejects built filters, dry runs and unsupported connection wrappers. It cannot detect deferred GORM scopes. For a native policy or resolver, configure `orm.Open` directly and share a caller-owned SQL transaction with `BindTx`.

## Own the transaction in GoForj

Use the callback session for every operation that belongs to the transaction. `ForUpdate` requires an existing PostgreSQL or MySQL transaction. A transaction created internally for a hook would release the lock before the caller could use it. The query rejects that case before running hooks. On a server database this example locks a row, updates it, and releases prepared statements before commit.

```go
return db.TransactionWith(ctx, &sql.TxOptions{
    Isolation: sql.LevelSerializable,
}, func(tx orm.DB) error {
    return tx.Prepared(8, func(session orm.DB) error {
        q := session.Query[dashboard.Monitor]()
        m, err := q.ForUpdate().ByID(ctx, monitorID)
        if err != nil {
            return err
        }
        _, err = q.WhereID(m.ID).Update(ctx, dashboard.Status{LastStatus: "up"})
        return err
    })
})
```

`Transaction` uses driver defaults. A nested call creates a savepoint. Nested options are rejected. On failure or panic the runtime rolls back the savepoint and attempts release with a bounded cleanup context. The outer transaction still decides durability. Discard any in-memory IDs after outer rollback. Treat cleanup failures as transaction failures. The caller retains ownership of pools and borrowed transactions.

Run one operation at a time on a transaction handle. Inside a nested transaction or hook, use the handle passed to that callback. An overlapping call on the parent returns `orm.ErrTxBusy` so a rollback cannot undo a parent write that reported success. Resume using the parent after the callback returns. The child handle then returns `sql.ErrTxDone`. Finish all work before returning from the callback.

For a borrowed `*sql.Tx`, call `BindTx` once and share the result. The guard also covers separate bindings of the same transaction. Sequence direct SQL calls yourself and roll back the borrowed transaction if a callback returns with unfinished work.

Membership edits lock the owner on PostgreSQL and MySQL. When a MySQL membership edit opens its own transaction and a `Before` hook is configured, it uses `READ COMMITTED`. A hook can read other tables before the owner lock. The subsequent link read needs to see changes committed while it waited.

Inside an existing MySQL transaction, the edit retains the caller’s isolation level and locks the matching links to see changes committed since an earlier snapshot. Keep these transactions short and index the owner and target columns together. If the database reports a deadlock, roll back the outer transaction. Retry the entire operation only when its side effects are safe to repeat.

On PostgreSQL and MySQL, chain `ForUpdate().SkipLocked()` to skip claimed rows or `ForUpdate().NoWait()` to fail immediately on contention. Both require a caller transaction. Use `dberrors.Classify(err)` from the optional `plugins/dberrors` module to distinguish lock contention, deadlocks, duplicate keys, foreign key violations and stale revisions. Keep the original error for `errors.Is` and `errors.As`. The application decides whether a retry is safe.

### Reuse SQL text

Sessions derived from one `orm.Open` call share SQL templates for up to eight logical tables accessed through `Model.Query`. For additional tables, the ORM builds SQL on each call. Generated models keep their own templates.

Each call resolves the physical table, applies the current policy and binds fresh arguments. The templates hold SQL text and identifiers. They keep no argument values, result rows or open statements.

For filtered counts, each mapping can reuse one additional template. It checks the table, dialect, filter order, operators and number of parameters before binding the current values. A different filter shape uses the regular SQL compiler.

### Count Boolean values with pgx

The optional pgx module can speed up repeated counts such as `monitors.Filter(m.Enabled.Eq(wantEnabled)).Count(ctx)`. PostgreSQL can plan a scan for each Boolean value. Database logs can show `TRUE` and `FALSE` in the SQL. If those values must stay private, use `db.WithoutAutomaticStatementReuse()` for that session.

Install the optional module in your application. It requires pgx v5.14.1 or later.

```sh
go get goforj.dev/orm/plugins/pgx@v0.1.0
```

In the file that opens the PostgreSQL pool, replace the blank import of `github.com/jackc/pgx/v5/stdlib` with this import.

```go
import _ "goforj.dev/orm/plugins/pgx"
```

Keep `sql.Open("pgx", dsn)`. The import enables the integration for eligible pgx pools throughout the process. The first count on each connection binds the value. For repeated counts with one typed Boolean equality, the integration checks the server's parameter type and the connection's codecs before it sends a constant. A NULL column matches neither value.

Each physical connection can keep up to four count queries. Each query uses private prepared statements for the bound value and each Boolean constant it encounters. That adds at most 12 statements per connection, or fewer if the pgx statement cache capacity is smaller. They stay until pgx clears them or the connection closes.

Transactions, explicit statement caches, SQL logging, pgx tracing, custom Boolean or result codecs and other query protocols keep the regular execution path. Writes always keep the `Eq` binding. The [PostgreSQL tests](integration/postgres_boolean_native_test.go) check the SQL received by the server.

### Reuse statements across requests

MySQL and MariaDB sessions automatically reuse repeated model reads, single-row inserts with generated keys, updates and deletes with bound parameters and SQL text up to 4,096 bytes. Pools never share a statement. Batch inserts, raw SQL, named SQL and transactions bypass automatic reuse. A full cache, a concurrent prepare or a rejected prepare leaves execution to the driver. If execution fails, the ORM returns the error without replaying the query.

The automatic cache holds up to 16 distinct SQL statements per pool and 128 across the process. Each connection may prepare a separate copy. The ORM checks once a minute and closes statements idle for more than a minute. An open cursor can finish reading its rows. Your application still owns the pool.

Use `db = db.WithoutAutomaticStatementReuse()` to leave preparation to the driver on that session. Other copies of the original session can still reuse statements. This setting leaves explicit caches available.

To control capacity and cleanup yourself, use [`db.WithStatementCache`](docs/writes.md#reuse-prepared-statements) to share prepared statements across requests. Pass a positive capacity and an unpinned, unprepared pool session. The cleanup function releases the statements and invalidates copies of the cached session. The original session still works. Transactions bypass the pool cache and can use `tx.Prepared` independently.

If your SQLite [authorizer](https://www.sqlite.org/c3ref/set_authorizer.html) checks permissions that vary by request, avoid sharing prepared statements across those requests. SQLite calls the authorizer when it compiles a statement. A later execution can reuse that statement without checking the new permissions.

If a callback owns the workers, call `Prepared` once around their lifetime. Pass the callback session to the workers and wait for them to stop before returning. Here `serveRequests` runs the application until shutdown.

```go
return db.Prepared(16, func(session orm.DB) error {
    return serveRequests(ctx, session)
})
```

The cache holds up to 16 distinct pairs of SQL text and resolved pool in this example. Each pool may prepare a statement on multiple connections. Identical SQL on a replica and a writer uses separate statements. Overflow and requests racing the first prepare execute directly. The callback closes its statements on exit. Captured sessions then return `sql.ErrTxDone`.

Transactions started inside a pool scope bypass its cache to keep every operation on the transaction connection. To reuse statements within one transaction, start with a regular session and call `tx.Prepared` as in the lock example. Calling `Prepared` inside another `Prepared` callback returns an error. [Lifetime tests](integration/session_test.go) cover routing, rollback, connection waits and cleanup.

## Route before querying

Use `orm.Replicas(primary, readerA, readerB)` for round-robin reads. A graph resolves one pool. A transaction resolves one writer and holds a single connection. `UpdateEach` routes by the model table. Pivot edits route by the parent table. An explicit `db.Transaction` starts without a model, so its resolver receives an empty table name. Use `Primary()` for read-after-write. An unavailable reader returns the error to the application. The runtime performs no failover or callback retry.

```go
pools := map[string]orm.Resolver{
    "1": orm.Replicas(east, eastReader),
    "2": orm.Replicas(west, westReader),
}
db := orm.Open(nil, orm.Config{
    Dialect: orm.Postgres,
    Resolve: func(ctx context.Context, route orm.Route) (*sql.DB, error) {
        resolve, ok := pools[route.Shard]
        if !ok {
            return nil, orm.ErrScope
        }
        return resolve(ctx, route)
    },
    Policy: tenantPolicy,
})
a, err := db.Shard("1").Primary().Query[catalog.Account]().ByID(ctx, id)
```

Choose a shard from authenticated application state before running the query. The application owns key placement. Use the pair of shard and local ID when IDs can overlap. A route alone does not authorize rows. For table partitioning, set `Config.Table` to return the physical table from a trusted mapping. The compiler accepts single identifiers. [Routing tests](integration/db_test.go) exercise both dimensions. [Endpoint tests](integration/session_test.go) use separate PostgreSQL servers with deliberately divergent data.

## Enforce visibility

A policy receives the logical table and shard for reads, writes, child loads, joins and subqueries. Reject unknown inputs. This example allows account operations only.

```go
func tenantPolicy(_ context.Context, r orm.Route) ([]orm.Constraint, error) {
    if r.Table != "accounts" || (r.Shard != "1" && r.Shard != "2") {
        return nil, orm.ErrScope
    }
    tenant, err := strconv.ParseInt(r.Shard, 10, 64)
    if err != nil {
        return nil, err
    }
    return []orm.Constraint{{Column: "tenant_id", Value: tenant}}, nil
}
```

Provide a rule for every permitted table. The [catalog fixture](integration/catalog_test.go) also covers profiles and tags. Its join table has no tenant column, so direct access to that table is unrestricted in the fixture. In a shared database, use a tenant column or enforce visibility in the database before exposing direct pivot queries. Reject other paths. A batch with a mismatched tenant fails atomically. A pinned session rejects switching shards.

Use `DeletedAt orm.DeletedAt` on a nullable timestamp column to enable soft deletion. A normal timestamp field alone does not opt in. Ordinary queries exclude deleted rows. Restore keeps the tenant predicate.

```go
q := db.Shard("1").Query[catalog.Account]().WhereID(id)
deleted, err := q.DeleteWhere(ctx)
restored, err := q.Restore(ctx)
```

## Choose callback scope

Declare typed methods on an application model. They receive the session pinned to the operation. The [callback tests](integration/edit_test.go) verify ordering, vetoes, recursion, panic handling and rollback.

```go
func (m *Monitor) BeforeCreate(_ context.Context, _ orm.DB) error {
    m.Name = strings.TrimSpace(m.Name)
    if m.Name == "" {
        return errors.New("monitor name is required")
    }
    return nil
}
```

| Entry point | Record callbacks |
|---|---|
| Insert and exact batch | BeforeSave, BeforeCreate, AfterCreate, AfterSave |
| Save of an existing key | BeforeSave, BeforeUpdate, AfterUpdate, AfterSave |
| DeleteRecord | BeforeDelete, AfterDelete |
| Model page | AfterFind after the cursor closes and children attach |
| Update, UpdateOne, UpdateByID, UpdateEach, CompareAndSwap, DeleteWhere, Restore, counters and pivot set writes | Operation callbacks only |
| No-ID import, upsert and conflict-ignore | Operation callbacks, models with create or save callbacks rejected |

`Each` skips `AfterFind`. Model reads with `Batches`, `PageAfter` and `AllAfter` run it on visible rows. Projections and joins are separate read shapes. A before hook may normalize a pending value. Re-entry into the same table and operation through the supplied hook session fails with `ErrRecursion`. An after hook can still veto the transaction. Use an outbox for external effects. Pending records are shallow copies, so pointer mutations outside the row cannot be rolled back.

```go
hooks := orm.Chain(authorize, audit)
db := orm.Open(pool, orm.Config{
    Dialect: orm.MySQL,
    Hooks: hooks,
    Observers: []orm.Observer{orm.Logging(logger)},
})
```

Each argument to `Chain` is an `orm.Hooks` value. Before callbacks run in declaration order and successful after callbacks run in reverse. `Hooks.Observe` receives raw errors for application handling. Driver errors can contain sensitive data. The `orm.Logging` observer omits statement text, arguments, shard names and driver messages.

## Log SQL statements

Call `Debug()` on a query to see the SQL it executes, including separate queries for eager loads. Without a configured logger, the query writes to standard error. The original session stays quiet.

```go
monitors, err := db.Query[dashboard.Monitor]().
	Debug().
	Filter(dashboard.Monitors().Enabled.Eq(true)).
	All(ctx)
```

With two matching monitors on SQLite, the console shows a line like this. The duration varies by run.

```text
SELECT "id","name","enabled","last_status","owner_id" FROM "monitors" WHERE "enabled" = ? · duration 40µs · rows 2
```

To log statements across a session, configure the logger before calling `Open`. This example logs errors and statements that take at least 250 ms. Call `Debug()` on a query to include faster statements too.

```go
logger := orm.NewConsoleLogger(os.Stderr)
logger.SlowThreshold = 250 * time.Millisecond
logger.SlowOnly = true
logger.ShowCaller = true
db := orm.Open(pool, orm.Config{Dialect: orm.SQLite, Logger: logger})
```

The console highlights slow statements in yellow and failures in red. This SQLite example uses a one-nanosecond threshold for the second query to demonstrate the warning. The last query targets a missing table.

![Console output showing a successful count, a slow read, and a failed count](docs/assets/query-logging.svg)

Set `NO_COLOR=1` or redirect output to a file for plain text. For structured logs, use `orm.NewLogger(slog.Default())`. The handler controls which levels it accepts.

Use placeholders for sensitive values. Both loggers include SQL text, including any literal values you put in it. They omit driver messages and hide bound arguments unless you enable `ShowArgs`. Use the `orm.Logging` observer above if SQL text must stay out of logs.

Read duration includes scanning and time spent in streaming callbacks. The row count includes rows read from the cursor, even a pagination lookahead row. `Raw` gives the callback control of the cursor, so its log omits the count. A statement can succeed even if the transaction later rolls back.

See the [statement logging tests](integration/logger_test.go) for prepared queries, eager loads, and rollbacks.

## Add telemetry

The optional [OpenTelemetry](plugins/otel/trace.go) and [Prometheus](plugins/prometheus/metrics.go) modules accept a caller-owned tracer and registry. Import only the providers you use. Register the histogram once per registry.

```go
metrics, err := prometheus.Register(registry)
if err != nil {
    return err
}
db := orm.Open(pool, orm.Config{
    Dialect: orm.Postgres,
    Observers: []orm.Observer{otel.Observe(tracer), metrics},
})
```

Durations represent logical operations, including child loads. Avoid summing parent and child durations as database time. The histogram labels are operation and result. Traces include the logical table, operation, row count and success state. There is no global provider registration.
