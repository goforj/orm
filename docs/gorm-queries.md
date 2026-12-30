# From GORM queries to GoForj

To keep your existing `*gorm.DB`, use the [compatibility module](../gorm/README.md). To move a single operation to GoForj ORM, [share the pool](../SESSIONS.md#migrate-one-gorm-operation) and [verify the stored rows](../GUIDE.md#verify-a-migration).

The [query cookbook](queries.md) includes runnable Go examples. This comparison uses [GORM v1.31.2](../benchmarks/go.mod). The tables cover all 52 public database methods in [chainable_api.go](https://github.com/go-gorm/gorm/blob/v1.31.2/chainable_api.go) and [finisher_api.go](https://github.com/go-gorm/gorm/blob/v1.31.2/finisher_api.go). The [generic API](https://github.com/go-gorm/gorm/blob/v1.31.2/generics.go), association operations, and SQL expressions have separate notes below.

A method name can hide several behaviors. In particular, check the result type of a grouped count, the order of a single-row query, and the fields a write will change.

## What the comparisons prove

| Question | Evidence |
| --- | --- |
| Do both clients return the same ranked groups and break ties the same way? | [TestQueryShapes](../benchmarks/shapes_test.go) compares the model query and a report with a GORM projection, including a winner outside the first page of parents. |
| Can a filtered subquery keep an eager load? | [TestQueryShapes](../benchmarks/shapes_test.go) compares ordered IDs after AND, OR, IN, offset, and limit. It checks the child count separately. |
| What do grouped counts, nullable distinct counts, first and last rows, and selected zero values mean? | [TestQuerySemantics](../benchmarks/shapes_test.go) runs both clients in the same transaction and checks stored rows. |
| Do typed joins preserve duplicate matches and unmatched parents? | [TestJoinVisibility](../benchmarks/shapes_test.go) checks inner and left joins on the same filtered check rows. |
| Do typed reads return the same values? | [TestColumnReads](../benchmarks/shapes_test.go) checks ordered columns, distinct values, totals, page boundaries, and children. |
| Do batch inserts, keyed edits, and deletes have the same effects? | [TestWriteParity](../benchmarks/shapes_test.go) checks stored values and remaining identities on separate sets of records. |
| Can a window query return the same results? | [TestWindowReport](../benchmarks/shapes_test.go) compares two executions of explicit SQL. Neither execution builds the window through typed methods. |
| Which examples run without GORM? | [Cookbook tests](../integration/cookbook_test.go) check native results against known fixtures. The [compile checks](../testdata/nativeapp/invalid.go.txt) exercise invalid model and column combinations. |

Run `make check-generated` to check the guide and [capability inventory](coverage.md) against the pinned GORM source. With Docker running, use `make test-databases` for the full integration suite on SQLite, PostgreSQL, MySQL, and MariaDB. The suite starts each server once and removes it after its tests and comparisons finish. PostgreSQL also starts a second instance for reader routing. SQLite runs in the test process.

The suite checks that every integration case named `TestName/sqlite` also passes on each server, including nested subtests. Engine-specific tests run against their own database.

Use `make parity` to run only the comparison checks. Both commands fail if a registered comparison skips a database.

The remaining rows map capabilities and limits. A native test checks the specified behavior against its fixture. Matching one example does not establish equivalence for other combinations of scopes, callbacks, or dialects.

## Build and read a query

| GORM | GoForj | Check before migrating |
| --- | --- | --- |
| `Model`, `Table` | [Model query](queries.md#start-with-the-database-session), [routing](../integration/db_test.go) | Use the generated table mapping. Use explicit SQL for derived tables, arbitrary aliases, or dynamic FROM expressions. |
| `Where`, `Not`, `Or` | [Filter, WhereNot, WhereAny](queries.md#combine-predicates) | Pass explicit comparisons, including zero values. Group OR branches under the common filters. Struct and map inference differ. |
| `Scopes` | A Go function that accepts and returns a generated query | Derive a query from the caller's session. Starting from a fresh pool loses transaction state. |
| `First`, `Take`, `Last` | [First with explicit ordering](queries.md#find-one-or-many) | GORM orders First and Last by primary key. GoForj First without an order can take any row. Check for `sql.ErrNoRows` on a miss. |
| `Find`, `FindInBatches` | [All, Each, Batches](queries.md#page-and-stream) | Batches uses a continuation key. Close a streaming cursor before reusing a single connection for another query. |
| `Order`, `Limit`, `Offset` | [Sort and pagination](queries.md#page-and-stream) | Add a unique tie breaker. Keep offsets out of cursor queries. Use an unpaged source for aggregates. |
| `Select`, `Omit`, `MapColumns` | [Report, Field, OrDefault](queries.md#select-fields-and-values) | Read into an explicit result. GoForj Select chooses fields for Update. There is no arbitrary runtime exclusion list for reads. |
| `Pluck`, `Distinct` | [From, All, First, Distinct](queries.md#select-fields-and-values) | Select a single mapped column with From. A distinct list can include NULL. COUNT(DISTINCT column) excludes NULL. Use `Report[R]().GroupBy(a, b).All(ctx)` for distinct pairs and a derived table in SQL to count those pairs. |
| `Group`, `Having`, `Count` | [GroupBy and aggregate reports](queries.md#aggregate-and-rank) | GORM Group followed by Count returns a scalar number of groups. GoForj GroupBy followed by Count returns one key and count per group. For a scalar group total without loading all groups, count a derived table in SQL. |
| `Joins`, `InnerJoins` | [Join, InnerJoinAs, LeftJoinAs](queries.md#subqueries-and-joins) | Two sources and one equality key. A pair per match differs from hydrating a graph. Use SQL for multiple joins, compound keys in ON, non-equality predicates, or a derived input. |
| `Preload` | [Nested paths and filtered loads](queries.md#load-relationships) | A path limit applies per parent. Filtering a path does not remove parents. Use WhereHas when a match is required. |
| `Clauses` | [Locks](writes.md#transactions-and-locks), [conflict targets](writes.md#handle-conflicts) | Supported clauses have specific methods. Use SQL for arbitrary clause injection, optimizer hints, and dialect-specific expressions. |
| `Row`, `Rows`, `Scan`, `ScanRows` | [Stream](queries.md#page-and-stream), [project](queries.md#select-fields-and-values), or [scan SQL](sql.md#use-explicit-sql) | Each owns the cursor. Use database/sql if the caller must own it or inspect arbitrary columns. |
| `Raw`, `Exec` | [RawAs results or Raw callback](sql.md#use-explicit-sql) or [sqlc in a shared transaction](../integration/sqlc_test.go) | Raw reads require an unscoped writer. Use database/sql or sqlc for arbitrary writes and bind all values. |

## Write and coordinate changes

| GORM | GoForj | Check before migrating |
| --- | --- | --- |
| `Attrs`, `Assign`, `FirstOrInit`, `FirstOrCreate` | [FindOrCreate](writes.md#handle-conflicts) or a lookup followed by Go initialization | FindOrCreate uses a unique key and preserves existing values. Assigning on both paths requires an explicit update or upsert. |
| `Create`, `CreateInBatches` | [Insert, InsertMany, InsertManyWithoutIDs, InsertRelated](writes.md#insert-rows-and-children) | Choose whether you need keys or stored defaults. Write associated graphs explicitly inside a transaction. |
| `Save` | [Save](writes.md#update-selected-fields) for a complete record | A missing existing key does not trigger a fallback insert. Use an explicit conflict target for that intent. |
| `Update`, `Updates`, `UpdateColumn`, `UpdateColumns` | [Selected model updates](writes.md#update-selected-fields), [atomic increments](writes.md#defaults-and-concurrent-edits) | Selected fields always write zero values. Filters, policies, and protected columns still apply. Check [record callbacks](../lifecycle.go) separately from bulk operations. |
| `Delete`, `Unscoped` | [Delete, DeleteRecord, OnlyDeleted, Restore](writes.md#delete-and-restore) | OnlyDeleted retains tenant policy. It cannot bypass all scopes or permanently purge a soft-deleted row. |
| `Transaction`, `SavePoint`, `RollbackTo` | [Transaction and nested callbacks](../SESSIONS.md) | Nested transactions use savepoints. Use the caller's SQL transaction for direct control of named savepoints. |
| `Begin`, `Commit`, `Rollback`, `Connection` | [BindTx](writes.md#transactions-and-locks) | The caller commits or rolls back a borrowed transaction. Use sql.Conn when the operation needs a pinned connection outside a transaction. |

## Beyond the traditional methods

- **Generic queries.** Compare [GORM's generic interfaces](https://github.com/go-gorm/gorm/blob/v1.31.2/generics.go) with the generated model queries. Use [selected fields and changes](writes.md#update-selected-fields) for Set, [Inspect](queries.md#combine-predicates) for parameterized read SQL, and [a path limit](queries.md#load-relationships) for LimitPerRecord. Inspect returns SQL and an argument count. It cannot act as a general clause builder.
- **Associations.** For [GORM association mode](https://gorm.io/docs/associations.html), load with a path, count with a relationship projection, and use [Attach, Replace, Detach, and Clear](writes.md#edit-relationships-and-composite-keys) for many-to-many links. Pivot edits change links. They do not delete the related models. Use InsertRelated for a single owned child. There is no implicit graph save.
- **Subqueries.** [InQuery and relationship predicates](queries.md#subqueries-and-joins) cover single-column membership and related existence. An ordered or paged inner query is rejected. Combine pairs with `a.Eq(x).And(b.Eq(y)).Or(...)` for membership in a known list. Use explicit SQL for arbitrary scalar or correlated subqueries, membership in a multi-column subquery, and subqueries in FROM or HAVING. See [GORM advanced queries](https://gorm.io/docs/advanced_query.html).
- **SQL expressions.** The [expression tests](../integration/expression_test.go) cover comparisons, casing, trimming, and nullable values. Use [explicit SQL](sql.md#use-explicit-sql) for unions, CTEs, windows, custom functions, and arbitrary arithmetic. See the [GORM SQL builder](https://gorm.io/docs/sql_builder.html).
- **Sessions and plugins.** Review [hooks, observers, transactions, replicas, routing, and the GORM bridge](../SESSIONS.md) separately. GORM plugins and callback chains are outside the query comparison.
