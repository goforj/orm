# Model operation benchmarks

Compare GoForj ORM, GORM, Laravel Go, Bun, Ent and handwritten Go `database/sql` on [PostgreSQL, MySQL, MariaDB and SQLite](https://goforj.dev/performance#bench-database). Use Go 1.27 or newer, Git, and Docker with Linux containers. The supplemental suites also need a C compiler and local Git tags. Run on an idle machine with consistent Docker resource settings.

The [v0.14.0 comparison](https://github.com/goforj/orm/tree/113158946b212ea035230e910fea7cec867f147a/benchmarks/models) uses the default ORM settings. The PostgreSQL client binds the Boolean filter with `Eq(true)`. The optional [pgx integration](../../SESSIONS.md#count-boolean-values-with-pgx) is disabled in this comparison. To reproduce an earlier chart, select **Reproduce** on that chart and use the linked revision.

## Compare a local change

From the ORM root, choose the workloads and competing clients before you run the test. Each case compares the GoForj code in your checkout with the [pinned release](go.mod), raw SQL and one other ORM.

```sh
make bench-model-compare CASES=postgres/count/bun,mysql/insert/bun,mariadb/delete/bun,sqlite/mixed/ent
```

Separate cases with commas. Each case takes the form `engine/operation/peer`.

| Part | Choices |
| --- | --- |
| Engine | `postgres`, `mysql`, `mariadb`, `sqlite` |
| Operation | `find`, `list`, `related`, `nested`, `count`, `insert`, `update`, `delete`, `mixed` |
| Peer | `bun`, `ent`, `gorm`, `laravel` |

One Docker worker runs all cases and starts one server at a time for the network databases. Each of the 12 rounds gives every client its own fixture, 32 warmup operations and a fresh copy of the data. Clients take turns doing five operations each. Each client runs 120 writes, 300 mixed operations or 600 reads per round. SQLite runs 600 operations for every case.

Check the two GoForj SQL traces before comparing timings. The report shows each round, per-operation medians and the geometric mean of the paired time ratios as a percentage change. Negative values favor the checkout. The exploratory 95% interval uses a Student t estimate on the log ratios. If the interval includes zero, the direction is uncertain.

A passing test verifies the workload checksums and final database state. Confirm any apparent gain or regression in a separate run, especially for writes where commit times can vary widely. The command leaves the release pins and performance page unchanged.

## Refresh the performance page

With the ORM and docs repositories checked out side by side as `orm` and `goforj-docs`, run this command from the ORM root.

```sh
make benchmark-models
# Verified 6480 primary samples and 480 Boolean Count diagnostic samples.
```

The runner builds the pinned clients and starts one disposable server per network database. After verification, it writes two snapshots to `goforj-docs/benchmarks/models`. The page reads PostgreSQL, MySQL and MariaDB from `results.json` and both SQLite drivers from `sqlite.json`. The four-engine file also retains the same go-sqlite3 samples for existing readers. Review and commit both snapshots in the docs repository. The command does not publish them.

Use `make benchmark-models DOCS_DIR=/path/to/docs` for a different checkout. Run these commands from the ORM root. The runner resolves relative paths from that directory.

Run just the main comparison with `go -C benchmarks run ./cmd/bench models --update /path/to/docs`. To keep the results local, omit `--update`. Check the four-engine file offline with `go -C benchmarks run ./cmd/bench models --check path/to/results.json`. Check each file from its recorded revision.

Run `go -C benchmarks run ./cmd/bench models --smoke` to test the four engines without recording timings. A separate process captures SQL through the driver before measurement. Each client must issue one statement for a find, two for a feed with comments, three for a blog archive and five for a mixed cycle. Laravel Go issues a second statement to read the inserted row on MySQL and MariaDB. The other insert paths use one statement. The page shows these differences alongside the corresponding Go branches extracted from the client functions.

### Compare SQLite drivers

Run both drivers in one container without starting the network databases. From the ORM root, run the comparison and check the saved file.

```sh
go -C benchmarks run ./cmd/bench models --sqlite
go -C benchmarks run ./cmd/bench models --sqlite --check benchmarks/models/sqlite.json
# Verified 2592 primary samples and 192 Boolean Count diagnostic samples.
```

Use `--sqlite --smoke` for a short check without saving results. Use `--sqlite --update /path/to/docs` to refresh only `benchmarks/models/sqlite.json` in the docs checkout.

The page opens on [GoForj SQLite](https://goforj.dev/performance#bench-database-sqlite-insert). Switch to [go-sqlite3](https://goforj.dev/performance#bench-database-sqlite3-insert) to see the same workload with the other driver. Each chart uses one driver for all six clients, including raw SQL. GoForj SQLite embeds a Go translation of SQLite. The go-sqlite3 driver calls the system SQLite library through cgo. The runner checks the actual driver, SQLite version, source ID and SQL traces across both sets of measurements. The two builds can differ in compiler settings and memory accounting.

Each round runs both drivers. They alternate the first turn within each block of 12 rounds. The second block starts with the opposite driver, so each driver goes first equally often for every client position and workload direction. The separate Boolean Count diagnostic follows the same rotation.

For inserts, raw SQL calls `LastInsertId` and the ORMs use `RETURNING` to read the generated key. Both paths return an ID for this fixture. The extra work to return a row is part of the measurement.

### Isolate client work

To investigate a slow PostgreSQL count, update or delete, run the [dispatch benchmark](dispatch_test.go) from the ORM root. It uses the six clients from the chart and a local `database/sql` driver. Each client builds its usual PostgreSQL query and receives a fixed count or one affected row. You can run it without Docker.

```sh
go -C benchmarks/models test -run '^$' -bench '^BenchmarkPostgresDispatch$' -benchmem -benchtime=100ms -cpu=1 .
```

Use `-bench '^BenchmarkPostgresDispatch$/^update$/^orm$'` to profile one path. By default the benchmark uses the release pinned in [go.mod](go.mod). To check a local change without editing the pins, use a temporary module file.

```sh
(
  set -eu
  work=$(mktemp -d)
  trap 'rm -f "$work/go.mod" "$work/go.sum" && rmdir "$work"' EXIT
  cp benchmarks/models/go.mod benchmarks/models/go.sum "$work/"
  go -C benchmarks/models mod edit -modfile="$work/go.mod" -replace="goforj.dev/orm=$PWD"
  go -C benchmarks/models test -modfile="$work/go.mod" -run '^$' -bench '^BenchmarkPostgresDispatch$' -benchmem -benchtime=100ms -cpu=1 .
)
```

The diagnostic includes query construction, argument binding and result handling. The driver accepts the same argument types as pgx and skips wire encoding, network traffic, server execution and commit waits. Use repeated samples to assess small changes. Only the full comparison produces database timings for the performance page.

### Compare bound and fixed Boolean filters

The main Count chart uses `q.Filter(p.Published.Eq(true)).Count(ctx)` for GoForj ORM. After the 24 primary rounds on each engine, the runner compares that call with `q.Filter(orm.IsTrue(p.Published)).Count(ctx)`. It also runs handwritten SQL with the same parameter and constant. All four queries count the same 1,000 published posts.

The [separate comparison](boolean.go) uses the same worker, database, warmup and timing rules. Each query runs 1,000 times per round for 24 rounds. The [schedule](../internal/models/boolean.go) balances positions and adjacent query pairs every four rounds. The runner checks the SQL, counts and final state, then stores the results under `booleanCount` in each database report. Open **Bound and fixed filters** under Count to see the results. These samples never enter the six-client ranking.

### Supplemental measurements

Use `make benchmark-supplement` to refresh only these reports. Keep the inputs committed so the page can link to the measured revision.

- [SQLite batches, relationships and pools](extended/README.md) compares GoForj models and generated SQL with sqlc and handwritten SQL. The file-backed pool tests measure actual concurrent throughput and individual p95 latency.
- [SQLite read APIs](alternatives/README.md) compares GoForj ORM and raw SQL with sqlx, Bob and XORM.
- Release history comes from [paired measurements](../isolated/RESULTS.md) on a fixed in-memory driver. The importer checks both release tags and every native sample. To replace this pair, run `make bench-regression BASE=v0.13.0 CURRENT=v0.14.0 SAMPLES=12 BENCHTIME=200ms BENCHCPU=4` with the desired tags and pass the printed results directory as `HISTORY=/path/to/results` to the refresh command. Check both releases use the intended source before publishing.

For an isolated run, dispatch the [Database benchmark report](../../.github/workflows/database-benchmarks.yml) workflow on main. It requires a dedicated Linux runner labeled `orm-benchmarks` with the tools above and Docker access. Choose the previous root tag as the baseline. The workflow compares it with the pinned ORM release and uploads five JSON files for review. It never deploys the site.

## Change a dependency

The comparison uses the released ORM pinned in [go.mod](go.mod). To measure a newer release, run these commands from the ORM root with your chosen version.

```sh
for module in benchmarks/models benchmarks/models/extended benchmarks/models/alternatives; do
  go -C "$module" get goforj.dev/orm@v0.14.0
  go -C "$module" mod tidy
done
```

After changing the Ent schema, run `go -C benchmarks/models generate ./ent` to regenerate the client. The generated package stays inside the benchmark module. Commit the dependency changes before refreshing. The runner records the Git revision and verifies that the measured inputs match it. Keep the ORM revision accessible when publishing the results.

## Load posts and comments

A [blog](blog/models.go) has many posts. Each post has many comments. Start with posts when the reader wants a feed across blogs. This query loads 20 published posts and their 40 comments in two queries.

```go
p := blog.Posts()
posts, err := db.Query[blog.Post]().
    Filter(
        p.Published.Eq(true),
        p.ID.Gte(startID),
    ).
    Sort(p.ID.Asc()).
    Limit(20).
    WithComments().
    All(ctx)
```

For a blog archive, start with the blog. The nested path loads the blog, its 20 posts including drafts, and their 40 comments in three queries.

```go
archive, err := db.Query[blog.Blog]().
    WithPosts(blog.Post{}.WithComments()).
    ByID(ctx, blogID)
```

Each post carries its own comments in `archive.Posts[i].Comments`. The fixtures assign two comments per post so a missing or misplaced comment fails verification.

## What each operation includes

The [PostgreSQL](postgres.sql), [MySQL and MariaDB](mysql.sql), and [SQLite](fixture.sql) fixtures each create 100 blogs, 2,000 posts and 4,000 comments. Posts with odd IDs are published. The runner advances the input ID from 1 to 1,000, cycles through 100 blogs for the archive and repeats the same predicate for the count.

| Operation | Work per iteration |
| --- | --- |
| Find by ID | Fetch all five columns of one post. |
| List | Fetch 20 published posts at or above the starting ID in ascending ID order. |
| Post comments | Fetch the same page and attach each pair of comments to its post. Raw SQL builds a map in Go. |
| Blog archive | Fetch one blog and attach its posts and their comments. |
| Count | Count all 1,000 published posts in SQL. |
| Insert | Publish a post with a unique title on the first blog and retrieve its generated ID. |
| Update | Change one post’s category from news to tech by primary key. |
| Delete | Delete one post by primary key. The fixture has no cascading deletes. |
| 80/20 mix | Read four posts by ID, then update the fifth post’s category. Each statement counts as one operation. |

All six clients run in one Go binary. [Laravel Go](laravel.go) uses [go.laravel.com/model](https://github.com/laravel/go-framework/tree/v0.7.0/model) for reads, writes and eager loading. Its structs map the same columns with Laravel Go’s relationship tags. A small `db.Driver` adapter supplies the same pool configuration and drivers as [the other clients](main.go), including the selected SQLite driver. The adapter does no query building or scanning.

One client container runs all four databases and both SQLite drivers. PostgreSQL, MySQL, and MariaDB each start once in a separate server container and join the client’s private loopback network in turn. SQLite runs inside the client container. The runner checks that PostgreSQL enables fsync and synchronous commits and that MySQL and MariaDB use InnoDB with `innodb_flush_log_at_trx_commit=1`. Other server settings use the pinned images’ defaults. Compare clients within a database because server defaults and storage costs differ. SQLite runs in memory. The runner checks the SQLite source ID on every sample. The image sets `GOMAXPROCS=1`. Each client executes serially on one connection. GORM skips its extra transaction wrapper so the database commits each write separately for all six clients. Models have no automatic timestamps. Updates and deletes use a key predicate without a preliminary read.

## How to read the numbers

Each database runs 24 rounds. The runner finishes one workload for all six clients before starting the next. Each client starts a fresh process, warms up for 32 operations and resets its tables before timing 1,000 operations. Half the rounds reverse the order of workloads. Each client starts in each of the six positions four times. The snapshot records that starting position, counting from zero.

For reads and in-memory SQLite, each client completes all 1,000 operations in one turn. For inserts, updates, deletes and the 80/20 mix on the three network databases, the clients take turns doing five operations each. A mixed turn includes four reads and one update. Every write commits separately. This [schedule](SCHEDULE.md) spreads changes in storage latency across clients.

Each worker keeps its own tables and connection pool. Only one worker runs at a time. Timing includes query construction, execution, result handling and a running checksum. The runner adds up the time spent in each worker’s active turns. It excludes startup, setup, handoffs and final verification.

GoForj ORM v0.14.0 can reuse [SQL templates](../../SESSIONS.md#reuse-sql-text) from warmup. Each generated model constructor can keep one template each for a lookup, count, insert, update and delete. It has separate slots for filtered reads, counts, updates and deletes, plus one count template for each fixed Boolean value. Every call still checks the table and query shape and binds the current arguments.

On MySQL and MariaDB, GoForj ORM v0.14.0 can prepare repeated model reads, single-row inserts, updates and deletes during warmup and reuse those statements during timing. Each call still sends its current parameters to the server. The benchmark uses the default session. To compare with driver-managed preparation in your application, use `db.WithoutAutomaticStatementReuse()`.

The first warmup page checks all parent values and child assignments. Timed reads contribute IDs, relationship counts or aggregate counts to the checksum. Writes contribute generated IDs or affected row counts. A separate query for [PostgreSQL](postgres-state.sql), [MySQL and MariaDB](mysql-state.sql), or [SQLite](state.sql) verifies row counts, ID sums, changed categories and inserted values after the timer stops.

The page flags timings whose sample standard deviation exceeds 10% of the mean. Deltas compare medians. The timing interval estimates the geometric mean ratio of same-round measurements using a Student t interval on log ratios. The two estimates can differ. These intervals describe individual comparisons without correction for multiple comparisons.

Time per operation is the median of the 24 run averages. The whiskers show the smallest and largest run averages. Operations per second is the reciprocal of the displayed time before rounding. Overlapping ranges alone cannot tell you whether a difference is reproducible.

For each run, the client reads Go’s process-wide `runtime.MemStats` before its first timed operation and after its last. The counters include any allocations in that process between turns. The page shows the median number of heap allocations (`Mallocs`) and allocated bytes (`TotalAlloc`) per operation across runs. Both include client and driver work. They exclude native allocations such as SQLite’s C heap and memory on database servers. Neither measures retained memory or peak usage.

These results include language runtime, driver and model costs. They do not predict request latency, concurrent throughput or performance on a remote database. The raw baseline uses Go and includes scanning and relationship assembly.
