# Database benchmarks

| Question | Evidence |
| --- | --- |
| How do model reads and writes compare with GORM, Eloquent and raw SQL? | [Run the PostgreSQL and SQLite comparison](models/README.md) |
| How does v0.8.0 compare with handwritten SQL, GORM and v0.7.0? | [19 client workloads](isolated/RESULTS.md) and [individual measurements](isolated/samples.csv) |
| How much does database execution change the comparison? | [Earlier SQLite, PostgreSQL and MySQL run](../RESULTS.md), including the [raw measurements](../measurements.csv) |
| What does my change cost? | [Compare two commits](#compare-a-change) with the same driver and fixtures |

## Reproduce the v0.8.0 results

Run this command from the repository root with Go 1.27 or newer, Python 3, Make, Git, tar and both release tags available locally. The [recorded run](isolated/RESULTS.md) used Go 1.27.5 and the [benchmark harness at b1cd2b6](https://github.com/goforj/orm/tree/b1cd2b6fef7983006aaefc59422fe9866d7fd0f8/benchmarks). The harness alternates which revision runs first. Each client reads the same fixture and checks its results.

```sh
make bench-compare CURRENT=v0.8.0 BASE=v0.7.0 SAMPLES=6 BENCHTIME=200ms BENCHCPU=4
```

In the [report](isolated/RESULTS.md), **Native** means GoForj ORM v0.8.0 and **Base native** means v0.7.0. Lower times and allocation counts are better. A win compares GoForj ORM with GORM in a single paired sample. For example, `Read/graph-2x4` loads eight parents with four children each. The SQL control uses handwritten scans. A missing SQL time means the case measures an ORM operation such as building a filter.

To refresh the published results, copy the report’s `summary.md` to `benchmarks/isolated/RESULTS.md` and `samples.csv` to `benchmarks/isolated/samples.csv`. Update the release names and machine details in this guide and `docs/orm.md.tmpl`, then run `python3 scripts/generate-readme.py`. It calculates the README medians from the six samples for each selected case.

## Measure client overhead

Run the 19 client workloads from the repository root with Go 1.27 or newer, Make, Git and Python 3. The driver runs in memory, so you can run this suite without Docker or a database server.

```sh
make bench
```

Open the printed `file://` URL in a browser. Expand each section to see allocations, bytes and, for parallel workloads, throughput and garbage collection. The runner creates a new temporary directory for every run. Copy the directory before cleanup if you want to keep the results.

| File | Contents |
|---|---|
| `index.html` | Browser report with medians, ranges and paired wins |
| `summary.md` | Comparison table for a pull request |
| `samples.csv` | Every sample, including iteration counts |
| `environment.txt` | Revisions, Go and GORM versions, CPU and run settings |
| `current-*.txt`, `base-*.txt` | Raw Go output for each run. Base files appear only in comparisons. |

### Compare a change

Use `BASE=HEAD` to compare local edits with the current commit. To compare a committed change with its parent, use `BASE=HEAD~1`. The comparison also requires `tar` and a locally available base revision.

```sh
make bench-compare BASE=HEAD
```

The defaults are five samples of 250 ms per case with four Go CPUs. For a longer comparison on an idle machine, run the following command.

```sh
make bench-compare BASE=HEAD~1 SAMPLES=10 BENCHTIME=1s BENCHCPU=4
```

### Measure model compilation

Each client sample also compiles a [consumer](contract/testdata/consumer/id.go) that reads only the ID of a dashboard monitor. Look for the median compile time and archive size near the top of the report. Each sample compiles the consumer once, regardless of `BENCHTIME`.

To measure the generated dashboard package and its consumer separately, run this command from the repository root.

```sh
go -C benchmarks test ./contract -run '^$' -bench '^BenchmarkCompile(Consumer|Dashboard)$' -benchtime=3x -count=3
```

The benchmark warms the dependencies, then calls the Go compiler on the same source files for each iteration. Compare `ns/op` and `archive-B` on the same machine and Go version. The archive includes compiler metadata and debugging information. Measure final binary size separately after linking your application.

### Interpret the results

The runner alternates revision order and reverses client order between samples. Compare medians, ranges and paired wins. Treat a small gap with overlapping ranges as inconclusive. Go benchmarks with longer durations execute more iterations per sample. Results include result checks and exclude pool initialization, fixture construction and cache warmup.

| Group | What it measures |
|---|---|
| Dispatch | Lookup and update of one monitor through the same in-memory `database/sql` driver. |
| Build | Filter compilation and nested preload registration without execution. Projections and joins include dispatch to an empty result set. GORM uses an explicit join and native builds derived tables. |
| Read | Scans of 1, 10, 100, 1,000 and 10,000 rows. Graphs have eight roots, two or three levels and 1, 4 or 16 children per owner at each level. |
| Parallel | One lookup or a lookup followed by an update per operation. Workers share a pool. GC/Mop counts process-wide collections per million operations. Pause time is the total GC pause divided by completed operations. |

The driver returns fixed rows and acknowledges updates without changing them. It performs no SQL evaluation, disk access, locking or network I/O. Fixture tests check every hydrated row, foreign key, query count and graph parameter count. Use the live database suites below to assess SQL behavior and end-to-end latency.

To focus on one case, run a standard Go benchmark directly.

```sh
go -C benchmarks test -run '^$' -bench '^BenchmarkRead$/^graph-3x16$' -benchmem -count=5 -cpu=4 ./isolated
```

## Measure database operations

The common CRUD, concurrent lookup and monitor traffic cases compare GoForj on GORM, plain GORM, handwritten `database/sql` and the [native backend](../README.md) on a shared schema. See the [measured results](../RESULTS.md) for client coverage and limits. To measure SQLite in memory, run the following command from the repository root.

```sh
go -C benchmarks test -run '^$' -bench BenchmarkDatabase -benchmem -benchtime=160x -count=9 -cpu=1 .
```

To include PostgreSQL in a temporary Docker container, use the repository's test script.

```sh
./scripts/test-postgres -run '^$' -bench BenchmarkDatabase -benchmem -benchtime=160x -count=9 -cpu=1 ./benchmarks
```

### SQL reports with named fields

`BenchmarkRawAs` selects the latest check for 1, 32 and 128 monitors. The SQL returns the columns in reverse struct order. Each client verifies every monitor and check ID before timing. Run from the repository root with Docker for the server cases.

```sh
go -C benchmarks test . -run '^TestWindowReport$' -bench '^BenchmarkRawAs$/^sqlite$' -benchmem -count=6 -benchtime=250ms -cpu=4
./scripts/test-postgres ./benchmarks -run '^TestWindowReport$' -bench '^BenchmarkRawAs$/^postgres$' -benchmem -count=6 -benchtime=250ms -cpu=4
./scripts/test-mysql ./benchmarks -run '^TestWindowReport$' -bench '^BenchmarkRawAs$/^mysql$' -benchmem -count=6 -benchtime=250ms -cpu=4
./scripts/test-mysql --mariadb ./benchmarks -run '^TestWindowReport$' -bench '^BenchmarkRawAs$/^mysql$' -benchmem -count=6 -benchtime=250ms -cpu=4
```

Each database uses one transaction across the four clients. `sql` scans rows directly with `database/sql`. `gorm` uses `Raw().Scan()`. Both `raw` and `rawas` reuse the transaction directly. Compare those two to measure the cost of mapping columns by name. MariaDB uses the MySQL driver.

### Grouped reports and selected updates

Run the same report with raw SQL, GORM, and the native ORM. Each query counts matching checks per monitor, filters the groups with `HAVING`, and returns the first 32 monitors in ID order. The benchmark verifies every count before timing the query and scan.

```sh
go -C benchmarks test -run '^TestQueryShapes$' -bench '^Benchmark(ProjectionScan|FailureReport|GroupedReport|ReportBinding|ComputedReport|SelectedUpdate)$' -benchmem -count=6 -cpu=4 .
```

`BenchmarkReportBinding` compares inferred names, explicit field addresses and GORM for the same grouped count and maximum. It checks that all three queries return the same 32 rows before timing.

`BenchmarkComputedReport` compares the same two binding styles on 32 monitors. It uppercases names, replaces missing owners with zero, counts matching checks and selects the highest matching check ID.

`BenchmarkProjectionScan` selects the ID and name of 32 monitors with `ProjectWith` and `Report[card]().All(ctx)`.

`BenchmarkFailureReport` counts filtered checks for 32 monitors. Compare `inferred` (the single unmapped field), `report` (an explicit field address), `native` (the released `ProjectWith` function) and `goforj` (the GORM adapter). All four use the same root filter, order, limit and relationship predicate.

The [report benchmark](report_test.go) compares the native model query (`model`) and the custom projection (`native`) on the same indexed fixture. The model query stores a model-sized key per result. The projection stores only the two selected values.

The [update benchmark](shapes_test.go) selects the same two fields in GoForj and GORM. Each iteration toggles the enabled flag on 32 monitors and clears their owner IDs. It checks the affected count on every write and reads the stored values after timing.

The reported time includes SQLite execution. Use `make bench-compare` to isolate changes to client overhead on the existing read, graph, and write paths.

## Atomic ingestion and sparse edits

Run both write comparisons on the same indexed fixtures. Each operation starts inside an existing transaction. The timer includes SQL construction and savepoints. It excludes input generation and fixture reset.

```sh
go -C benchmarks test -run 'TestAtomicIngestion|TestMonitorEdits' -bench 'BenchmarkAtomicIngestion|BenchmarkMonitorEdits' -benchmem -benchtime=10x -cpu=1 .
```

`BenchmarkAtomicIngestion` inserts 2,048 checks and updates 128 monitors. Compare `callbacks` with `gorm_maps` to measure the cost of mapping rows for GORM create callbacks. Both build maps inside the timed operation, insert 128 checks per statement, and protect the inserts with a savepoint. Neither copies generated IDs into the input records.

The `sql` and `gorm` cases also insert 128 checks per statement. The `gorm` case uses structs and fills in their IDs. GoForj's `exact` case returns generated IDs. Its `direct` case skips create callbacks and ID retrieval, with 1,024 rows per insert on PostgreSQL and MySQL and 128 on SQLite.

`BenchmarkMonitorEdits` changes status, assignment, or both for 1, 32, or 128 monitors. Compare `UpdateEach` with the same handwritten CASE logic through GORM Exec and database/sql. Every variant alternates values so MySQL counts each target as changed. The tests check explicit NULL and false values as well as omitted fields.

## Workload

Each sample starts with 128 monitors and three checks per monitor. All implementations use the same driver and run serially inside an open transaction on one connection. Timing includes query construction, driver calls, row scanning, and relationship assembly. Connection setup, seeding, committing, and durable storage are outside the measurement. PostgreSQL timings include the round trip to the local Docker container. Allocation metrics cover the Go process.

A single insert supplies four values and reads back the generated ID. Updates alternate the status so each iteration changes the target rows. A page reads 32 monitors in primary-key order. The preload reads the same page plus 96 checks using two queries and attaches the checks to their parents. The native client starts each query with `db.Query[dashboard.Monitor]()`. Native GORM uses its model API with a warmed schema cache. Handwritten SQL reuses the query text and binds its values on each call.

### Compare batch inserts

Run both SQLite cases from the repository root. Each result covers 32 rows in an open transaction. The benchmark checks the stored values after the timer stops.

```sh
go -C benchmarks test -run '^TestInsertWithoutIDs$' -bench '^BenchmarkDatabase$/^db=sqlite$/^op=insert32_(bulk|without_ids)$/^api=(sql|gorm|native)$' -benchmem -benchtime=200ms -count=8 -cpu=4 .
```

Compare clients within the same case. `native` uses GoForj ORM, `gorm` uses GORM directly, and `sql` uses `database/sql`. The separate `goforj` label in the full suite identifies the GoForj GORM adapter.

- `insert32_bulk` reads back generated IDs. All three clients use one multi-row insert on SQLite for these 32 identical rows. For different values, see the [key matching rules](../GUIDE.md#write-records) and [SQLite statement counts](../integration/sqlite_keys_test.go).
- `insert32_without_ids` stores the same values in one multi-row insert. GoForj uses `InsertManyWithoutIDs`. GORM uses a struct without an ID field to skip key retrieval. SQL executes the insert without `RETURNING`.

The GoForj timings include a savepoint for both cases. The separate `insert32_loop` benchmark measures 32 calls to the single-row API.

### Measure inserts on a shared table

Run these commands from the repository root with Docker running. Each command starts a disposable server and removes it after the run.

```sh
./scripts/test-mysql ./benchmarks -run '^$' -bench '^BenchmarkMySQLChecks$' -benchmem -benchtime=150ms -count=6 -cpu=4
./scripts/test-mysql --mariadb ./benchmarks -run '^$' -bench '^BenchmarkMySQLChecks$' -benchmem -benchtime=150ms -count=6 -cpu=4
```

The [benchmark](mysql_test.go) writes repeated monitor IDs and statuses to a permanent InnoDB table. Only the primary key is unique. The timer includes metadata checks, savepoints and ID readback in an open transaction. It excludes the rollback between samples.

Read `inserts/op` for the number of insert statements the server executed per batch. With the supplied server settings, expect one insert for 32 or 128 rows and three for 257 rows. The counter excludes metadata queries and key lookups. Compare `ns/op` for the total time in the ORM call.

## Query setup, concurrent reads and committed writes

`BenchmarkWorkload` compares three clients on a two-column table with assigned string keys. Each run creates and drops a randomly named table so all four connections can see the same rows. Use a disposable database with permission to create tables. SQLite uses a private file.

```sh
go -C benchmarks test -run TestWorkload -bench BenchmarkWorkload -benchmem -benchtime=200x -count=3 -cpu=4 .
./scripts/test-postgres -run TestWorkload -bench 'BenchmarkWorkload/db=postgres' -benchmem -benchtime=200x -count=3 -cpu=4 ./benchmarks
./scripts/test-mysql -run TestWorkload -bench 'BenchmarkWorkload/db=mysql' -benchmem -benchtime=200x -count=3 -cpu=4 ./benchmarks
```

- `setup` builds a key filter without executing SQL. The SQL client reuses fixed text and retains the key. Both ORMs start from warmed metadata.
- `lookup` reads one row. `parallel` runs the same lookup with four workers at `-cpu=4`. Parallel ns/op measures elapsed time divided by total operations across workers.
- `commit` increments a counter in one transaction. `import` builds and inserts 32 rows in one transaction. Divide allocations per import by 32 for allocations per row.

Each read and write checks for one driver statement. The benchmarks count commits separately and verify the final row count and sum after timing stops. The database scripts use temporary storage, so commit timings depend on the local fixture.

## Concurrent monitor traffic

`BenchmarkMixed` measures eight workers reading and incrementing a single counter. `BenchmarkMonitorTraffic` spreads requests across 32 monitors. Half the reads and half the writes target two busy monitors. Each writer updates a failure total and one of four history buckets in the same transaction. Each reader checks that the buckets add up to the total in one ordered query.

The concurrent SQLite fixtures use a private file in WAL mode so readers can keep their snapshot while a writer commits. Each connection waits up to five seconds for another writer. Compare SQLite runs with the same journal mode.

Run fixed operation counts to compare one worker on one connection, eight workers on four connections, and eight workers on eight connections.

```sh
go -C benchmarks test -run TestMonitorTraffic -bench BenchmarkMonitorTraffic -benchmem -benchtime=1024x -count=6 -cpu=8 .
./scripts/test-postgres -run TestMonitorTraffic -bench 'BenchmarkMonitorTraffic/postgres' -benchmem -benchtime=1024x -count=6 -cpu=8 ./benchmarks
./scripts/test-mysql -run TestMonitorTraffic -bench 'BenchmarkMonitorTraffic/mysql' -benchmem -benchtime=1024x -count=6 -cpu=8 ./benchmarks
```

One request in eight writes. All clients use the same transaction wrapper, including the SQL control. Pool warmup and final verification run outside the timer. Compare throughput with p50 and p95 request latency, pool waits and allocations. Latency includes time spent waiting for a connection.

## Scan cost by page size

`BenchmarkScan` reads 10, 100, 1,000 and 10,000 rows in primary key order. The narrow projection reads an ID, nullable text and nullable binary data. The wide projection adds 30 integer columns. Each reader checks every field before timing starts and measures one driver query per page.

```sh
go -C benchmarks test -run TestScanPages -bench BenchmarkScan -benchmem -benchtime=10x -count=5 -cpu=1 .
./scripts/test-postgres -run TestScanPages -bench 'BenchmarkScan/db=postgres' -benchmem -benchtime=10x -count=5 -cpu=1 ./benchmarks
./scripts/test-mysql -run TestScanPages -bench 'BenchmarkScan/db=mysql' -benchmem -benchtime=10x -count=5 -cpu=1 ./benchmarks
```

Divide `allocs/op` by `rows/op` for allocations per row. The SQL reader reuses query text and reserves the full page up front. Both ORMs build a fresh query and manage their own result capacity. Each fixture has exactly one page of rows, so a full reservation fits this workload. In an application, a large limit can return only a few rows.

Use `BenchmarkProjection` to compare GoForj result shapes on the same table. It reads one column with `Values`, three or 33 columns with `Project`, and all 33 columns with the model query. Each case reads 1, 32 or 1,000 rows in one statement.

```sh
go -C benchmarks test -run TestProjectedPages -bench BenchmarkProjection -benchmem -benchtime=100x -count=4 -cpu=1 .
```

## Recursive reads

`BenchmarkTree` follows two, three and five child edges from 17 roots. Each parent has two children. The fixture includes an extra level so the test can detect reads beyond the requested depth.

```sh
go -C benchmarks test -run TestTree -bench BenchmarkTree -benchmem -benchtime=50x -count=4 -cpu=1 .
./scripts/test-postgres -run TestTree -bench 'BenchmarkTree/db=postgres' -benchmem -benchtime=50x -count=4 -cpu=1 ./benchmarks
./scripts/test-mysql -run TestTree -bench 'BenchmarkTree/db=mysql' -benchmem -benchtime=50x -count=4 -cpu=1 ./benchmarks
```

Each implementation checks every node, its parent and sibling order before timing. At five hops, all three return 1,071 nodes. All three issue six reads on PostgreSQL and MySQL. On SQLite, GoForj splits the last 272 parent IDs into batches of 256 and 16 for seven reads. GORM and the SQL reader use six. Divide `allocs/op` by `nodes/op` to compare allocations per node.

## Many-to-many reads

Run the membership benchmark to compare loading 300 owners and 1,500 links. The shared case reuses five tags. The unique case loads a different tag for every link. The filtered case returns one tag for 299 owners and an empty slice for the last owner.

```sh
go -C benchmarks test -run Membership -bench BenchmarkMemberships -benchmem -benchtime=40x -count=5 -cpu=1 .
./scripts/test-postgres -run Membership -bench 'BenchmarkMemberships/db=postgres' -benchmem -benchtime=40x -count=5 -cpu=1 ./benchmarks
./scripts/test-mysql -run Membership -bench 'BenchmarkMemberships/db=mysql' -benchmem -benchtime=40x -count=5 -cpu=1 ./benchmarks
```

Each sample uses connection-local temporary tables. The SQL reader uses one left join and reconstructs the collections. GORM uses three reads. GoForj uses three reads on PostgreSQL and MySQL. SQLite splits key lists into batches of 256, so GoForj uses four reads for shared and filtered tags and nine for unique tags. The fixture gives tags and links the same relative order. A separate GoForj test reverses the pivot order for one owner and checks that the other owners keep their order.

## Comparing query engines

Run the same five operations on each engine with these commands.

```sh
ops='op=(select1|filtered32|nested32|update32|insert32_bulk)$'
go -C benchmarks test -run TestGraphPages -bench "BenchmarkDatabase/db=sqlite/$ops" -benchmem -benchtime=160x -count=5 -cpu=1 .
./scripts/test-postgres -run TestGraphPages -bench "BenchmarkDatabase/db=postgres/$ops" -benchmem -benchtime=160x -count=5 -cpu=1 ./benchmarks
./scripts/test-mysql -run TestGraphPages -bench "BenchmarkDatabase/db=mysql/$ops" -benchmem -benchtime=160x -count=5 -cpu=1 ./benchmarks
```

The filtered page selects 32 enabled monitors in descending ID order from a fixture with every other monitor disabled. The nested page adds 96 checks and 192 notes. Each check shares its ID with a different kind of note owner. The test verifies the owner, order and contents of the full graph across all three APIs. The SQL implementation reuses fixed placeholder lists because the fixture has a known number of children. A general loader also needs to handle variable fan-out and key batching.

The update changes 32 rows in one statement. The batch insert measures the default identity sequence on a private table. SQL and native GORM rely on the fixture’s key order. On MySQL the SQL benchmark reads back the inserted keys in a second query. GoForj also protects the batch with a savepoint and preserves input-to-key correspondence.

## Local baseline

Medians of nine samples with 160 operations per sample. The host was an Apple M4 Max running macOS 26.5.2 with Go 1.27.5 and one Go scheduler processor. The PostgreSQL server ran version 16.16 with its data directory on tmpfs. The raw samples include nanoseconds, bytes, and allocations per operation. [Benchmark output](testdata/m4-max.txt)

### SQLite

| Operation | SQL µs | GORM µs | GoForj µs | SQL allocs | GORM allocs | GoForj allocs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Insert one | 5.1 | 8.1 | 8.9 | 26 | 76 | 112 |
| Update one | 3.0 | 5.6 | 6.2 | 13 | 63 | 88 |
| Select one | 9.1 | 11.6 | 11.4 | 29 | 78 | 100 |
| Select 32 | 25.3 | 45.1 | 35.2 | 283 | 472 | 355 |
| Update 32 | 9.0 | 11.3 | 11.6 | 13 | 63 | 88 |
| Load 32 monitors and 96 checks | 133.8 | 200.9 | 149.1 | 820 | 1,866 | 997 |
| Insert 32, loop | 176.2 | 329.7 | 377.0 | 885 | 2,488 | 3,637 |
| Insert 32, one statement | 62.1 | 72.2 | n/a | 127 | 331 | n/a |

### PostgreSQL

| Operation | SQL µs | GORM µs | GoForj µs | SQL allocs | GORM allocs | GoForj allocs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Insert one | 87.1 | 89.5 | 89.4 | 23 | 73 | 107 |
| Update one | 87.1 | 95.3 | 94.6 | 11 | 61 | 86 |
| Select one | 87.7 | 91.4 | 91.3 | 36 | 87 | 107 |
| Select 32 | 102.0 | 115.5 | 106.5 | 228 | 420 | 303 |
| Update 32 | 165.5 | 168.0 | 169.0 | 11 | 61 | 86 |
| Load 32 monitors and 96 checks | 296.3 | 331.5 | 287.6 | 674 | 1,724 | 854 |
| Insert 32, loop | 2,630.1 | 2,850.8 | 3,013.0 | 767 | 2,367 | 3,455 |
| Insert 32, one statement | 131.0 | 163.1 | n/a | 126 | 359 | n/a |

On PostgreSQL, inserting 32 rows through the GoForj loop took 3.01 ms. Native GORM took 2.85 ms for the same loop and 0.163 ms with one multi-row insert. These samples predate InsertMany.

Single-row PostgreSQL selects took about 91 µs through either ORM. GoForj allocated 107 times per select, native GORM 87, and handwritten SQL 36. PostgreSQL preload timings varied across samples, especially for handwritten SQL. Treat small timing differences on the Docker path as inconclusive.


## InsertMany

These historical measurements predate multi-row key readback. At that revision, PostgreSQL used one command per chunk of up to 128 rows. SQLite and MySQL issued one insert per row. See [Compare batch inserts](#compare-batch-inserts) to measure the current implementation.

The table shows medians for 32 inserts from five samples of 160 operations with one scheduler processor. SQLite uses an in-memory database. PostgreSQL runs in a local Docker container. [Raw samples](testdata/insert-many-m4-max.txt)

| Engine | Operation | Data statements | µs/op | Bytes/op | Allocs/op |
| --- | --- | ---: | ---: | ---: | ---: |
| How do model reads and writes compare with GORM, Eloquent and raw SQL? | [Run the PostgreSQL and SQLite comparison](models/README.md) |
| SQLite | GoForj loop | 32 | 357.2 | 231,613 | 3,642 |
| SQLite | GoForj InsertMany | 32 | 487.0 | 209,997 | 3,111 |
| SQLite | GORM Create | 1 | 67.4 | 24,717 | 331 |
| PostgreSQL | GoForj loop | 32 | 2876.6 | 246,017 | 3,455 |
| PostgreSQL | GoForj InsertMany | 1 | 374.2 | 90,734 | 821 |
| PostgreSQL | GORM Create | 1 | 138.0 | 35,214 | 359 |

## Parity checkpoint

Five samples of 160 operations at runtime commit `e611392`, using Go 1.27.5 on the Apple M4 Max with one scheduler processor. The table gives median microseconds per complete operation. The raw output includes the SQL baseline, bytes and allocations for every sample. [Raw samples](testdata/parity-m4-max.txt)

| Operation | SQLite GORM | SQLite GoForj | PostgreSQL GORM | PostgreSQL GoForj |
| --- | ---: | ---: | ---: | ---: |
| Insert one | 23.6 | 26.3 | 111.8 | 79.8 |
| Update one | 15.6 | 17.1 | 82.3 | 85.3 |
| Select one | 30.0 | 31.2 | 95.3 | 75.9 |
| Select 32 | 44.9 | 35.5 | 114.6 | 105.0 |
| Update 32 | 11.6 | 11.9 | 156.5 | 169.4 |
| Insert 32 in a loop | 325.0 | 370.8 | 2683.7 | 2869.6 |
| Bulk insert 32 | 67.7 | 481.0 | 131.6 | 366.6 |
| Preload 32 parents and 96 children | 196.4 | 164.8 | 318.6 | 279.4 |

Single-row SQLite reads used 100 allocations through GoForj and 78 through native GORM. For the preloaded page, GoForj used 997 allocations and native GORM used 1,866. Bulk insert keeps its generated-ID and atomicity guarantees. GoForj used one data statement on PostgreSQL and 32 on SQLite. Timing varied between runs, particularly for single-row operations.

To repeat the checkpoint, use the PostgreSQL benchmark command above with `-count=5`. It also runs the SQLite cases.

### MySQL 8.4.13

The same eight operations run against connection-local InnoDB tables. For the SQL bulk insert, the driver supplies the first generated ID and the benchmark reads the actual keys back from its private table in a second statement. At this checkpoint, GoForj used an individual insert for each ID. Native GORM uses its batch create behavior with the server’s default auto-increment step. [Five-sample raw output](testdata/mysql-parity-m4-max.txt)

| Operation | SQL µs | GORM µs | GoForj µs | SQL allocs | GORM allocs | GoForj allocs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Insert one | 146.9 | 118.8 | 118.9 | 10 | 59 | 85 |
| Update one | 122.1 | 120.5 | 124.7 | 11 | 61 | 89 |
| Select one | 123.3 | 128.0 | 123.3 | 30 | 81 | 101 |
| Select 32 | 134.5 | 147.6 | 141.4 | 222 | 414 | 297 |
| Update 32 | 166.9 | 179.4 | 176.7 | 11 | 61 | 89 |
| Insert 32 in a loop | 4748.9 | 5317.4 | 5337.0 | 320 | 1,919 | 2,751 |
| Bulk insert 32 | 410.5 | 245.0 | 5440.8 | 127 | 307 | 2,218 |
| Load 32 parents and 96 children | 449.5 | 515.6 | 478.6 | 698 | 1,748 | 878 |

To reproduce these medians, run the MySQL benchmark against a disposable local container.

```sh
./scripts/test-mysql -run '^$' -bench 'BenchmarkDatabase/db=mysql' -benchmem -benchtime=160x -count=5 -cpu=1 ./benchmarks
```

### Upsert replacements

Measure one and 100 conflicting writes against the same SQLite unique index. Each iteration flips the stored flag on every row. These cases exercise plain `Upsert` without the extra read that `UpsertReturning` requests.

```sh
go -C integration test -run '^$' -bench '^BenchmarkUpsert$' -benchmem -count=6 -cpu=4 .
```

### Typed filters

Compile two predicates and a sort key for PostgreSQL without executing the query. The `typed` case includes `Columns()`, `plural` uses `db.Query[dashboard.Monitor]()` and `dashboard.Monitors()`, and `original` uses string predicates. The test checks that these three forms produce identical SQL and enforces the allocation budget for both typed forms. The `gorm` case uses GORM's `DryRun` mode.

```sh
go -C benchmarks test -run '^TestTypedFilter$' -bench '^BenchmarkFilterSyntax$' -benchmem -benchtime=250ms -count=6 -cpu=4 .
```

### Compare typed queries with GORM

Run the two clients against the same fixture and transaction. The subquery selects 32 monitors and loads their checks. The update changes a status and increments a counter for 32 rows in one statement. The grouped report ranks counts in the [result comparison](shapes_test.go) and measures a page ordered by monitor ID in the [benchmark](report_test.go).

```sh
go -C benchmarks test -run '^Test(QueryShapes|WindowReport|TypedFilter)$' -bench '^Benchmark(TypedWorkloads|GroupedReport|FilterSyntax)$' -benchmem -count=6 -benchtime=350ms -cpu=4 .
```

The default database is in-memory SQLite. To check the results against disposable servers, run these commands from the repository root with Docker running.

```sh
./scripts/test-postgres ./benchmarks -run '^Test(QueryShapes|WindowReport)$' -count=1
./scripts/test-mysql ./benchmarks -run '^Test(QueryShapes|WindowReport)$' -count=1
./scripts/test-mysql --mariadb ./benchmarks -run '^Test(QueryShapes|WindowReport)$' -count=1
```

`TestWindowReport` compares explicit SQL in both clients. It does not measure the typed builder. Run timing comparisons without race instrumentation on an idle machine. Compare repeated samples and allocation counts before drawing conclusions.

## Historical regression checks

Run `make bench-regression BASE=origin/main` from the repository root on an idle machine. The runner builds the same isolated harness against the working tree and a local Git revision. Set `CURRENT` to compare two commits. It alternates their execution order and prints the report location before applying the budgets. Each run saves the raw samples, environment, CSV, Markdown summary, and HTML report.

The default is ten pairs at 250 ms per benchmark. Use at least ten pairs and a timed duration. For example, run `make bench-regression BASE=v0.1.0 SAMPLES=16 BENCHTIME=500ms` to collect more samples.

- For each native workload, the runner counts pairs where elapsed time grew by more than 10%. It uses a one-sided sign test with a 5% threshold divided by the number of workloads. With 19 client workloads, one consumer compile, and ten pairs, all ten must exceed the threshold to fail that workload.
- The consumer fails if its median archive size grows by more than 2%. Compare revisions that expose the same model API when you want to isolate compiler costs.
- For sequential client workloads, median allocations may grow by at most 2%. The byte allowance is the larger of 16 bytes and 2%. Parallel memory measurements remain visible in the report because scheduling affects them.
- Tests also bound the cost of ordinary filters, a nested preload, and a filtered relationship query. Run `go -C benchmarks test -run '^TestTypedGraphBudget$' -bench '^BenchmarkTypedGraph$' -benchmem -count=6 .` for the complete query construction example.

The isolated driver excludes server execution. Review [real database results](#compare-typed-queries-with-gorm) separately. A passing timing check can miss smaller regressions. Inspect the ranges and repeat on an idle host if results vary widely.
