# Model operation benchmarks

Compare GoForj ORM, GORM, Laravel Eloquent and handwritten Go `database/sql` on [PostgreSQL and SQLite](https://goforj.dev/performance#bench-models). Use Docker with Linux containers and Node.js 22.22 or 24. Run on an idle machine with consistent Docker resource settings.

## Refresh the performance page

With the ORM and docs repositories checked out side by side as `orm` and `goforj-docs`, run this command from the ORM root.

```sh
make benchmark-models
# Verified all 448 samples.
```

The runner builds the pinned clients, starts a disposable PostgreSQL server, runs both comparisons and replaces `goforj-docs/benchmarks/models/results.json` only after all checks pass. The page reads its charts, versions and source revision from this file. Review and commit the snapshot in the docs repository. The command does not publish it.

To use a different docs checkout, run `node benchmarks/models/run.mjs --update /path/to/docs`. To keep the results local, omit `--update`. Check a saved run offline with `node benchmarks/models/run.mjs --check path/to/results.json`.

## Change a dependency

The comparison uses the released ORM pinned in [go.mod](go.mod). To measure a newer release, run `go -C benchmarks/models get goforj.dev/orm@latest` and `go -C benchmarks/models mod tidy`. Commit the dependency changes before refreshing. The runner records the Git revision and verifies that the measured inputs match it. Keep the ORM revision accessible when publishing the results.

## What each operation includes

The [PostgreSQL](postgres.sql) and [SQLite](fixture.sql) fixtures each create 2,000 monitors and 4,000 checks. Odd monitor IDs are enabled. Each monitor has one successful check and one failed check. Each operation advances the input ID from 1 to 1,000, except for the count, which repeats the same predicate.

| Operation | Work per iteration |
| --- | --- |
| Find by ID | Fetch all five columns into one model or Go struct. |
| List | Fetch 20 enabled monitors at or above the starting ID in ascending ID order. |
| Relationships | Fetch the same page, load 40 checks in a second query and attach each pair to its parent. Raw SQL builds a map in Go. |
| Count | Count all 1,000 enabled monitors in SQL. |
| Insert | Write one new monitor, including a unique name and a null owner, and retrieve its generated ID. |
| Update | Change one status from up to down by primary key. |
| Delete | Physically remove one monitor by primary key. The fixture has no cascading deletes. |

[Go clients](main.go) share a binary and use the same driver per database. [Eloquent](eloquent.php) uses Laravel’s database package with PDO. PostgreSQL runs over loopback in a private network namespace with fsync and synchronous commits enabled. SQLite runs in memory. All clients run in the same image with the same SQLite shared library. The runner checks the SQLite source ID on every sample. The image sets `GOMAXPROCS=1`. Each client executes serially on one connection. GORM skips its extra transaction wrapper so the database commits each write separately for all four clients. Models have no automatic timestamps. Updates and deletes use a key predicate without a preliminary read.

## How to read the numbers

Each round starts a fresh process per client. Clients rotate through all four positions twice. The second set reverses client order, and alternate rounds reverse workload order. Each workload warms up for 32 iterations and resets the fixture before timing 1,000 operations. Timing includes query construction, execution, result handling and a running checksum. It excludes process startup, fixture setup and verification.

The first warmup page checks all parent values and child assignments. Timed reads contribute IDs, relationship counts or aggregate counts to the checksum. Writes contribute generated IDs or affected row counts. A separate [PostgreSQL](postgres-state.sql) or [SQLite](state.sql) query verifies row counts, ID sums, changed statuses and inserted values after the timer stops.

Time per operation is the median of the eight run averages. The whiskers show the smallest and largest run averages. Operations per second is the reciprocal of the displayed time before rounding. Overlapping ranges warrant another run before drawing conclusions about small differences.

These results include language runtime, driver and model costs. They do not predict request latency, concurrent throughput or performance on a remote database. The raw baseline uses Go and includes scanning and relationship assembly. It cannot isolate Eloquent’s overhead relative to PHP’s PDO.
