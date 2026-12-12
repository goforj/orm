# Native ORM experiment

This branch tests whether GoForj can run model queries directly through `database/sql`. The existing ORM remains the reference implementation. The experiment uses hand-written model adapters in [dashboard](dashboard/monitor.go). The current generator still produces GORM bindings.

## Query a monitor

In a caller that owns a SQLite `*sql.DB` named `pool`, import `github.com/goforj/orm/native` and `github.com/goforj/orm/native/dashboard`. The pool needs the dashboard tables. [TestNativeGraph](../benchmarks/native_test.go) exercises the full graph against the shared benchmark fixture.

```go
db := native.Open(pool, native.Config{Dialect: native.SQLite})
monitors, err := dashboard.Monitor{}.Query(db).
    Where("enabled = ?", true).
    OrderByDesc("id").
    Limit(32).
    WithChecks(dashboard.Check{}.WithNotes()).
    All(ctx)
```

For a populated page of this size, the engine reads the monitors, their checks, and the notes for those checks in three statements. The note filter excludes monitors with the same owner ID. Larger graphs split child queries into groups of 500 parent keys. Each cursor closes before another query starts.

Use a filtered update struct to keep explicit zero values. The following call clears the status.

```go
n, err := dashboard.Monitor{}.Query(db).
    Where("id = ?", monitorID).
    Update(ctx, dashboard.Status{LastStatus: ""})
```

## Route before building SQL

[DBResolver](https://gorm.io/docs/dbresolver.html) selects a source or replica before a transaction starts. Its [callback implementation](https://github.com/go-gorm/dbresolver/blob/master/callbacks.go) treats locking reads differently and preserves the active transaction. The native resolver receives explicit routing information. This example assumes an application map of trusted pool pairs.

```go
db := native.Open(nil, native.Config{
    Dialect: native.Postgres,
    Resolve: func(ctx context.Context, r native.Route) (*sql.DB, error) {
        pools, ok := shards[r.Shard]
        if !ok {
            return nil, errors.New("unknown shard")
        }
        if r.Write {
            return pools.Writer, nil
        }
        return pools.Reader, nil
    },
})
east := db.Shard("east")
monitor, err := dashboard.Monitor{}.Query(east.Primary()).ByID(ctx, id)
```

Choose the shard from trusted application state. `Primary()` reads from the writer when a replica could be stale. A transaction resolves once with an empty table name, so the resolver needs a database choice independent of the first statement. An ordinary graph resolves once using the root table. A read graph pins the pool only. Use a transaction when you need one connection and choose an appropriate isolation level in the application.

[GORM sharding](https://gorm.io/docs/sharding.html) uses a [SQL rewriting plugin](https://github.com/go-gorm/sharding/blob/main/sharding.go). The experiment separates database selection from physical table mapping. `Config.Table` maps a trusted shard and logical table name to a validated identifier before SQL generation. [TestRoutes](db_test.go) covers both decisions. No SQL parsing, cross-shard fanout, distributed commit, automatic replica failover, or shard-key inference is implemented. The shard selects storage. It does not authorize rows. The caller must ensure every row in a batch belongs on the chosen shard.

## Hooks and transactions

[GORM model hooks](https://gorm.io/docs/hooks.html) and [operation callbacks](https://gorm.io/docs/write_plugins.html) solve different problems. The current GoForj mapping uses scalar values and deliberately skips model hooks. Existing applications must opt into any new lifecycle behavior.

- The native operation policy runs once per logical query. `Hooks.Before` can reject work. `Hooks.After` sees affected rows. For writes, either hook can fail the transaction. Use the supplied session for related work. Guard against re-entering the same hook.
- Exact inserts also support typed `BeforeCreate(context.Context, native.DB) error` and `AfterCreate(context.Context, native.DB) error` methods. The first can normalize values. The second sees the assigned key. Hooked rows execute individually. The fast batch path rejects these models.
- `Hooks.Observe` receives timing, operation metadata and the result error. Validation can fail before dispatch. The callback can see driver errors containing sensitive data. Redact errors before logging.
- Nested calls use [savepoints](https://gorm.io/docs/transactions.html). A successful inner call can still roll back with its caller. Send irreversible effects through a transactional outbox. An after hook is too early for email or webhooks.

[The driver tests](db_test.go) reject a write after reading its generated key and verify rollback through the caller's transaction. Pending values use a shallow copy. A hook that mutates shared pointers or external state cannot be undone by a database rollback.

## Features to preserve before considering a switch

| Area | Design requirement |
|---|---|
| [Scopes](https://gorm.io/docs/scopes.html) and [soft deletion](https://gorm.io/docs/delete.html) | Apply visibility at compilation on every root, child, count, projection, update, delete, and conflict path. Prove a grouped OR cannot escape it. Keep restore and bypass explicit. A hook that only sees metadata cannot enforce this. |
| [Associations](https://gorm.io/docs/associations.html) and [preloading](https://gorm.io/docs/preload.html) | Port the existing many-to-many, composite key, polymorphic, nested limit, and related aggregate contracts. Keep relationship persistence explicit. This spike covers has-many and a discriminator filter. |
| [Data types](https://gorm.io/docs/data_types.html) and [serializers](https://gorm.io/docs/serializer.html) | Preserve driver Scanner and Valuer behavior, nullable and custom keys, context-aware conversion, and distinct omitted, null, and zero updates. Test codec failures before publication. |
| [Locking](https://gorm.io/docs/advanced_query.html) and [optimistic versions](https://github.com/go-gorm/optimisticlock) | Keep locks on the selected writer. Add compare-and-swap updates with conflict detection before generalizing retries. Never replay an application transaction. |
| [Batch creation](https://gorm.io/docs/create.html) and [updates](https://gorm.io/docs/update.html) | Keep generated IDs paired with inputs. Test trigger gaps and suppression. Port competing-index rejection before enabling explicit-target MySQL upserts. Keep hook ordering distinct for rows and statements. |
| [Sessions](https://gorm.io/docs/session.html), [context](https://gorm.io/docs/context.html), and [errors](https://gorm.io/docs/error_handling.html) | Preserve cancellation, error identity, diagnostics, transaction ownership, and an inspectable SQL plan. Map missing-row behavior deliberately. The experiment returns sql.ErrNoRows. Existing callers can check gorm.ErrRecordNotFound. |
| [Prepared statements](https://gorm.io/docs/performance.html), [logging](https://gorm.io/docs/logger.html), and [metrics](https://gorm.io/docs/prometheus.html) | Bound caches by pool and SQL shape. Close transaction-owned statements. Expose parameter-free timing and pool stats through optional adapters. |
| [SQL safety](https://gorm.io/docs/security.html) | Separate bound values from validated identifiers and trusted expressions. Keep the current raw SQL and join use cases behind an explicit routing contract. The spike accepts a small comparison grammar. |

Keep load balancing, tracing exporters, distributed key generators, and shard placement in application adapters. Defer [schema migration](https://gorm.io/docs/migration.html), arbitrary callback replacement, SQL rewriting, and automatic association saves. None is necessary to evaluate the execution engine.

## Run the comparison

Run these commands from the repository root. The two server scripts start temporary Docker databases.

```sh
go test -race ./native/... ./benchmarks
go test -run '^$' -bench '^Benchmark(Database|ConcurrentLookup)$' -benchmem -count=5 ./benchmarks
./scripts/test-postgres -race -count=1 ./native/... ./benchmarks
./scripts/test-mysql -race -count=1 ./native/... ./benchmarks
```

The CRUD benchmark borrows the same transaction and temporary tables for equivalent operations. Each client gets a fresh fixture. Concurrent lookup uses eight workers and four connections. The native tests import SQL drivers directly. Use `go list -deps ./native/...` to inspect the runtime packages. The containing module still requires GORM for its reference implementation.
