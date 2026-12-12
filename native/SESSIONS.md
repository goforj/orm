# Sessions and application boundaries

## Share a transaction with sqlc

One application pool can serve both model queries and generated SQL. With sqlc's `database/sql` target, pass the same `*sql.Tx` to both clients. This example writes through the ORM and reads through sqlc before the caller commits.

```go
tx, err := pool.BeginTx(ctx, nil)
if err != nil {
    return err
}
defer tx.Rollback()

models := db.BindTx(tx)
report := queries.WithTx(tx)
a := catalog.Account{TenantID: 1, Name: "edge"}
if err := a.Query(models).Insert(ctx, &a); err != nil {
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

The [integration test](integration/sqlc_test.go) checks both directions, tenant isolation, commit and rollback. The [report SQL](integration/sqlc/reports.sql) contains its own tenant and deletion predicates. An ORM policy cannot rewrite statements sent by another client. The caller must open the borrowed transaction on the intended writer and shard. This example uses [sqlc WithTx](https://docs.sqlc.dev/en/latest/howto/transactions.html) and does not require a sqlc runtime dependency. To regenerate the fixture, run `sqlc generate` with sqlc v1.31.1 from `native/integration/sqlc`. The pgx-native sqlc target expects a different transaction type.

## Own the transaction in GoForj

Use the callback session for every operation that belongs to the transaction. `ForUpdate` requires an existing PostgreSQL or MySQL transaction. A transaction created internally for a hook would release the lock before the caller could use it. The query rejects that case before running hooks. On a server database this example locks a row, updates it, and releases prepared statements before commit.

```go
return db.TransactionWith(ctx, &sql.TxOptions{
    Isolation: sql.LevelSerializable,
}, func(tx native.DB) error {
    return tx.Prepared(8, func(session native.DB) error {
        q := dashboard.Monitor{}.Query(session)
        m, err := q.ForUpdate().ByID(ctx, monitorID)
        if err != nil {
            return err
        }
        _, err = q.WhereID(m.ID).Update(ctx, dashboard.Status{LastStatus: "up"})
        return err
    })
})
```

`Transaction` uses driver defaults. A nested call creates a savepoint. Nested options are rejected. On failure or panic the runtime rolls back the savepoint and attempts release with a bounded cleanup context. The outer transaction still decides durability. Discard any in-memory IDs after outer rollback. Treat cleanup failures as transaction failures. Prepared scopes reuse up to the requested number of distinct statements, execute overflow directly and invalidate captured sessions at callback exit. The caller retains ownership of pools and borrowed transactions. [Lifetime tests](integration/session_test.go)

## Route before querying

Use `native.Replicas(primary, readerA, readerB)` for round-robin reads. A graph resolves one pool. A transaction resolves one writer and holds a single connection. `UpdateEach` routes by the model table. Pivot edits route by the parent table. An explicit `db.Transaction` starts without a model, so its resolver receives an empty table name. Use `Primary()` for read-after-write. An unavailable reader returns the error to the application. The runtime performs no failover or callback retry.

```go
pools := map[string]native.Resolver{
    "1": native.Replicas(east, eastReader),
    "2": native.Replicas(west, westReader),
}
db := native.Open(nil, native.Config{
    Dialect: native.Postgres,
    Resolve: func(ctx context.Context, route native.Route) (*sql.DB, error) {
        resolve, ok := pools[route.Shard]
        if !ok {
            return nil, native.ErrScope
        }
        return resolve(ctx, route)
    },
    Policy: tenantPolicy,
})
a, err := catalog.Account{}.Query(db.Shard("1").Primary()).ByID(ctx, id)
```

Choose a shard from authenticated application state before running the query. The application owns key placement. Use the pair of shard and local ID when IDs can overlap. A route alone does not authorize rows. For table partitioning, set `Config.Table` to return the physical table from a trusted mapping. The compiler accepts single identifiers. [Routing tests](integration/db_test.go) exercise both dimensions. [Endpoint tests](integration/session_test.go) use separate PostgreSQL servers with deliberately divergent data.

## Enforce visibility

A policy receives the logical table and shard for reads, writes, child loads, joins and subqueries. Reject unknown inputs. This example allows account operations only.

```go
func tenantPolicy(_ context.Context, r native.Route) ([]native.Constraint, error) {
    if r.Table != "accounts" || (r.Shard != "1" && r.Shard != "2") {
        return nil, native.ErrScope
    }
    tenant, err := strconv.ParseInt(r.Shard, 10, 64)
    if err != nil {
        return nil, err
    }
    return []native.Constraint{{Column: "tenant_id", Value: tenant}}, nil
}
```

Provide a rule for every permitted table. The [catalog fixture](integration/catalog_test.go) also covers profiles and tags. Its join table has no tenant column, so direct access to that table is unrestricted in the fixture. In a shared database, use a tenant column or enforce visibility in the database before exposing direct pivot queries. Reject other paths. A batch with a mismatched tenant fails atomically. A pinned session rejects switching shards.

Use `DeletedAt native.DeletedAt` on a nullable timestamp column to enable soft deletion. A normal timestamp field alone does not opt in. Ordinary queries exclude deleted rows. Restore keeps the tenant predicate.

```go
q := catalog.Account{}.Query(db.Shard("1")).WhereID(id)
deleted, err := q.DeleteWhere(ctx)
restored, err := q.Restore(ctx)
```

## Choose callback scope

Declare typed methods on an application model. They receive the session pinned to the operation. The [callback tests](integration/edit_test.go) verify ordering, vetoes, recursion, panic handling and rollback.

```go
func (m *Monitor) BeforeCreate(_ context.Context, _ native.DB) error {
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
| No-ID import and upsert | Operation callbacks, models with create or save callbacks rejected |

Cursor iteration does not run AfterFind. Use model pages for that callback. Projections and joins are separate read shapes. A before hook may normalize a pending value. Re-entry into the same table and operation through the supplied hook session fails with `ErrRecursion`. An after hook can still veto the transaction. Use an outbox for external effects. Pending records are shallow copies, so pointer mutations outside the row cannot be rolled back.

```go
hooks := native.Chain(authorize, audit)
db := native.Open(pool, native.Config{
    Dialect: native.MySQL,
    Hooks: hooks,
    Observers: []native.Observer{native.Logging(logger)},
})
```

Each argument to `Chain` is a `native.Hooks` value. Before callbacks run in declaration order and successful after callbacks run in reverse. `Hooks.Observe` receives raw errors for application handling. Driver errors can contain sensitive data. The built-in logger omits statement text, arguments, shard names and driver messages.

## Add telemetry

The optional [OpenTelemetry](plugins/otel/trace.go) and [Prometheus](plugins/prometheus/metrics.go) modules accept a caller-owned tracer and registry. Import only the providers you use. Register the histogram once per registry.

```go
metrics, err := prometheus.Register(registry)
if err != nil {
    return err
}
db := native.Open(pool, native.Config{
    Dialect: native.Postgres,
    Observers: []native.Observer{otel.Observe(tracer), metrics},
})
```

Durations represent logical operations, including child loads. Avoid summing parent and child durations as database time. The histogram labels are operation and result. Traces include the logical table, operation, row count and success state. There is no global provider registration.
