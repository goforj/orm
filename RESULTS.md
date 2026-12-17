# Native backend measurements

For the 19 client workloads measured without a database server, see the [isolated results](benchmarks/isolated/RESULTS.md) and [reproduction instructions](benchmarks/README.md#reproduce-the-recorded-comparison). The measurements below include database execution.

Native used fewer bytes and allocations than GoForj on GORM in all 30 cases and fewer than direct GORM in 28. Median latency was lower in 24 cases against GoForj on GORM and 25 against direct GORM. Server timing varied widely. Native beat direct GORM in at least five of six samples in 12 cases. Direct GORM had lower median latency for 32-row bulk inserts on all three engines. The native path retrieves exact generated keys. Check the guarantees your application needs before choosing a batch strategy.

## Method

The measurements predate the package move. GoForj refers to the compatibility runtime on GORM v1.31.2. Native refers to the implementation now at the root. The native client used generated dashboard bindings. The common insert cases do not request a full row reload. The host was an Apple M4 Max running Go 1.27.5 with four Go CPUs. SQLite ran in process. PostgreSQL 16 and MySQL 8.4 ran in disposable containers. The same driver and schema served all four clients on each engine. The common benchmark includes query construction and excludes setup and commit of the caller transaction.

The first four numeric columns show median microseconds per operation from six samples of 96 operations, alternating the client order in forward and reverse pairs. The last columns compare bytes and allocations per operation for GoForj on GORM and native. The [measurements](measurements.csv) include all six timing samples per client. Compare samples at the same position within a workload. For example, native MySQL select32 ranged from 111 to 1,070 microseconds. These counts describe this run and do not establish statistical significance. The SQL control is hand-written for the workload. It does not implement a general ORM.

| Engine | Operation | SQL | GORM | GoForj | Native | Bytes, GoForj / native | Allocs, GoForj / native |
|---|---|---:|---:|---:|---:|---:|---:|
| SQLite | select1 | 13.8 | 16.3 | 14.2 | 12.9 | 5,317 / 1,550 | 79 / 38 |
| SQLite | select32 | 31.7 | 42.4 | 31.9 | 28.8 | 10,463 / 6,848 | 290 / 253 |
| SQLite | filtered32 | 41.5 | 52.8 | 40.4 | 33.3 | 11,974 / 8,258 | 311 / 261 |
| SQLite | preload32 | 132.1 | 226.5 | 144.7 | 115.8 | 51,496 / 29,530 | 746 / 611 |
| SQLite | nested32 | 691.3 | 866.5 | 641.9 | 442.1 | 142,968 / 86,468 | 2,400 / 2,087 |
| SQLite | insert1 | 7.4 | 11.0 | 18.5 | 8.1 | 6,614 / 1,799 | 98 / 39 |
| SQLite | insert32_loop | 212.2 | 539.9 | 641.9 | 231.3 | 210,298 / 57,996 | 3,184 / 1,280 |
| SQLite | insert32_bulk | 68.4 | 86.2 | 474.0 | 125.9 | 174,538 / 28,169 | 2,720 / 700 |
| SQLite | update1 | 4.0 | 7.1 | 12.2 | 4.7 | 4,589 / 1,482 | 70 / 30 |
| SQLite | update32 | 10.1 | 14.0 | 19.3 | 10.8 | 4,588 / 1,481 | 70 / 30 |
| PostgreSQL | select1 | 220.1 | 230.7 | 235.7 | 197.3 | 5,928 / 2,154 | 85 / 44 |
| PostgreSQL | select32 | 267.8 | 786.5 | 196.5 | 263.2 | 10,840 / 7,102 | 237 / 196 |
| PostgreSQL | filtered32 | 210.3 | 271.3 | 270.0 | 517.8 | 11,750 / 7,871 | 255 / 203 |
| PostgreSQL | preload32 | 1,042.4 | 731.0 | 743.5 | 691.8 | 52,564 / 36,980 | 601 / 465 |
| PostgreSQL | nested32 | 1,268.1 | 1,201.8 | 1,242.8 | 1,316.7 | 153,733 / 102,307 | 1,886 / 1,571 |
| PostgreSQL | insert1 | 172.5 | 386.6 | 310.1 | 242.2 | 6,960 / 2,238 | 92 / 35 |
| PostgreSQL | insert32_loop | 9,811.4 | 8,393.3 | 8,393.1 | 8,334.7 | 222,556 / 71,374 | 2,976 / 1,151 |
| PostgreSQL | insert32_bulk | 700.7 | 236.5 | 754.8 | 1,318.9 | 48,839 / 36,062 | 532 / 161 |
| PostgreSQL | update1 | 302.0 | 288.8 | 370.2 | 222.4 | 4,758 / 1,650 | 68 / 28 |
| PostgreSQL | update32 | 761.6 | 735.1 | 332.3 | 266.8 | 4,764 / 1,651 | 68 / 28 |
| MySQL | select1 | 1,090.5 | 671.0 | 517.4 | 346.8 | 5,572 / 1,813 | 79 / 38 |
| MySQL | select32 | 1,229.6 | 607.9 | 1,105.6 | 156.5 | 10,978 / 7,112 | 231 / 187 |
| MySQL | filtered32 | 962.3 | 866.3 | 465.5 | 774.1 | 11,881 / 8,030 | 250 / 198 |
| MySQL | preload32 | 2,451.8 | 3,032.1 | 1,796.1 | 1,960.2 | 54,920 / 39,198 | 594 / 454 |
| MySQL | nested32 | 2,875.4 | 4,273.7 | 3,233.6 | 3,071.0 | 154,140 / 89,892 | 1,866 / 1,551 |
| MySQL | insert1 | 862.5 | 882.8 | 931.5 | 459.6 | 5,840 / 1,249 | 70 / 21 |
| MySQL | insert32_loop | 24,696.7 | 35,176.4 | 29,285.4 | 28,994.4 | 186,703 / 39,984 | 2,271 / 672 |
| MySQL | insert32_bulk | 2,523.2 | 1,884.5 | 15,735.7 | 15,359.1 | 143,622 / 20,064 | 1,721 / 319 |
| MySQL | update1 | 742.8 | 851.2 | 939.2 | 398.8 | 4,680 / 1,570 | 68 / 28 |
| MySQL | update32 | 994.0 | 780.4 | 1,498.0 | 337.4 | 4,692 / 1,569 | 68 / 28 |

## Longer comparisons

These earlier experiments compare specific revisions and configurations. The refreshed table above uses a separate measurement window.

Six alternating pairs per server used 160 operations per sample. Separate diagnostic builds changed one variable at a time. These runs used different measurement windows from the table.

- PostgreSQL exact 32-row batches took 524 µs on native and 440 µs on GoForj on GORM. Native lost all six pairs. Omitting savepoint release in a diagnostic build reduced 540 µs to 421 µs over six samples of 220 operations. Keep the cleanup so a long caller transaction does not accumulate savepoints.
- MySQL pages of 32 took 119 µs on native and 207 µs on GoForj. In six alternating samples of 512 operations, native took 128 µs with a validated literal limit and 246 µs with a bound limit. The difference applies to the tested query with no other parameters.
- SQLite single updates reversed the initial slowdown in six pairs of 8,192 operations. Native took 5.65 µs and GoForj 8.70 µs. MySQL single updates similarly reversed in six pairs of 320 operations, at 324 µs and 397 µs. Short measurements alone were misleading.
- MySQL concurrent lookups stayed slower in six pairs of 8,192 operations. Native reached 6,402 operations/s at p95 2.57 ms versus 7,212 at 2.31 ms. Both waited for pooled connections on nearly every operation. The allocation advantage did not translate to higher throughput.

### Selecting a list of keys

`WhereIDs` binds scalar IDs directly. For a compound key, it groups the columns into a tuple and matches the complete pair. The [key list benchmarks](integration/filter_test.go) compare the same calls before and after this change, with `222223b` as the baseline.

| Workload | Before | After | Allocations before | Allocations after |
|---|---:|---:|---:|---:|
| Compile 128 scalar IDs | 4.22 µs | 2.13 µs | 166 | 6 |
| Compile 128 compound keys | 46.11 µs | 7.06 µs | 1,203 | 263 |
| Read 128 pairs on SQLite | 480 µs | 322 µs | 1,580 | 802 |
| Read 128 pairs on PostgreSQL | 2,045 µs | 1,981 µs | 1,621 | 682 |
| Read 128 pairs on MySQL | 1,016 µs | 508 µs | 1,452 | 670 |

The compiler cases call `Inspect` with PostgreSQL placeholders and no database connection. The reads include compilation, execution and scanning. Each query selects every 32nd row of a 4,096-row table with a compound primary key. PostgreSQL latency changed little. All three engines needed fewer Go allocations.

Each median covers six samples per binary in alternating order on the same host. Compilation ran for 400 ms per sample. Each read sample ran 180 iterations. Run these commands at the repository root to measure the current checkout.

```sh
go -C integration test -run '^$' -bench '^BenchmarkNativeKeyLists$' -cpu=4 -benchtime=400ms .
go -C integration test -run '^$' -bench '^BenchmarkKeyPairRead$/sqlite$' -cpu=4 -benchtime=180x .
./scripts/test-postgres -run '^$' -bench '^BenchmarkKeyPairRead$/postgres$' -cpu=4 -benchtime=180x ./integration
./scripts/test-mysql -run '^$' -bench '^BenchmarkKeyPairRead$/mysql$' -cpu=4 -benchtime=180x ./integration
```

### Two tags for one account

[BenchmarkLimitedTags](integration/catalog_test.go) loads one account with its two highest visible tags. The account has 1,050 links. The tag with the highest label belongs to another tenant. The benchmark checks both returned IDs on each iteration.

Previously, Go read all 1,050 links and 1,049 visible tags before keeping two. For a single parent with a unique pair of link keys, the target query can apply membership, visibility and the limit together. The account and its two tags take two queries in total. Multiple parents and callbacks that need the link rows retain the separate link read.

On SQLite, median time fell from 1.497 ms to 0.764 ms. Allocated bytes fell from 523,052 to 8,180 per read and allocations fell from 10,674 to 127. The baseline was `976e0b0`. Each binary ran six alternating samples of 180 iterations.

```sh
go -C integration test -run '^$' -bench '^BenchmarkLimitedTags$' -cpu=4 -benchtime=180x .
```

### Two tags per account

[BenchmarkOwnerPages](integration/catalog_test.go) requests two tags for each of 16 accounts. Each account has 128 links. In the distinct case the accounts share no tags. In the shared case every account has the same 128 tags.

The loader reads link keys into an index and streams visible tags in the requested order. It closes the cursor when every linked account has two tags. If one account has too few visible tags, the cursor runs to the end. Only selected tags need nested loads. The database still executes the ordered query and the driver can receive more rows than Go scans.

| Database | Tags | Before | After | Bytes per read before | Bytes per read after |
|---|---|---:|---:|---:|---:|
| SQLite | Distinct | 3.327 ms | 2.458 ms | 1,069,693 | 509,962 |
| SQLite | Shared | 1.294 ms | 1.223 ms | 331,584 | 152,453 |
| PostgreSQL | Distinct | 3.096 ms | 2.734 ms | 973,342 | 478,044 |
| PostgreSQL | Shared | 1.232 ms | 1.203 ms | 296,718 | 121,567 |
| MySQL | Distinct | 3.986 ms | 2.818 ms | 1,023,314 | 495,823 |
| MySQL | Shared | 1.809 ms | 1.896 ms | 316,070 | 138,902 |

The baseline was `171918d`. Each binary ran six samples of 224 reads in alternating order. The table reports medians. Allocated bytes fell by more than half in all six cases. Server latency varied, particularly for shared tags on MySQL. In six longer samples of 768 reads per binary, the MySQL shared case took 2.102 ms before and 2.710 ms after. In 20 alternating pairs of 128 reads, the medians were 1.888 ms before and 1.791 ms after. The new version won 13 pairs. Treat the latency difference for shared MySQL tags as inconclusive.

Run one sample for each database from the repository root.

```sh
go -C integration test -run '^$' -bench '^BenchmarkOwnerPages$/sqlite/' -cpu=4 -benchtime=224x .
./scripts/test-postgres -run '^$' -bench '^BenchmarkOwnerPages$/postgres/' -cpu=4 -benchtime=224x ./integration
./scripts/test-mysql -run '^$' -bench '^BenchmarkOwnerPages$/mysql/' -cpu=4 -benchtime=224x ./integration
```

### Walking a filtered result set

[BenchmarkNativeBatches](integration/cursor_test.go) scans 8,192 SQLite rows in pages of 32, ordered by primary key. The offset loop issued a fresh query with the number of rows already visited. `Batches` sought past the previous key. Median traversal time fell from 10.23 ms to 4.37 ms. Allocated bytes rose from 1,291,076 to 1,443,945 per traversal. The comparison used six alternating samples per method with 28 traversals per sample.

```sh
go -C integration test -run '^$' -bench '^BenchmarkNativeBatches$' -cpu=4 -benchtime=28x .
```

### Scalar key binding

An earlier generator revision stopped emitting a key adapter for scalar IDs. A follow-up SQLite run compared two native binaries against the same benchmark fixture, using commit `0908b50` as the baseline. Eight samples per binary alternated in ABBA order with Go 1.27.5, four CPUs and 400 ms per case. The median `select1` allocation count fell from 51 to 49 per lookup. Counts held at 28 for `update1`, 47 for `insert1`, 971 for `insert32_bulk` and 2,133 for `nested32`. The update case measures a filtered set update. MySQL's additional locking read for `UpdateOne` is outside this comparison.

### Compiler and batch follow-up

The next pass used `c1d6d97` as the baseline. The same machine ran the two native benchmark binaries in alternating order. The SQLite results use four 350 ms samples per binary. PostgreSQL used eight samples per binary with 1,024 iterations for 32 rows and 24 iterations for ingestion. Times are medians.

| Workload | Previous time | New time | Allocations before / after |
|---|---:|---:|---:|
| SQLite lookup | 12.91 µs | 9.65 µs | 49 / 40 |
| SQLite page of 32 | 30.63 µs | 28.29 µs | 262 / 254 |
| SQLite nested page | 405.8 µs | 388.8 µs | 2,133 / 2,109 |
| SQLite exact insert of 32 | 181.0 µs | 172.6 µs | 970 / 963 |
| PostgreSQL exact insert of 32 | 559.7 µs | 556.6 µs | 230 / 163 |
| PostgreSQL ingestion with exact IDs | 18.06 ms | 14.89 ms | 5,796 / 5,478 |

At this checkpoint, PostgreSQL batches of up to 32 rows used a short union. Larger chunks collect the generated keys in an array with one position per input and read them with ordinality. A suppressed insert leaves a null slot and fails the operation. The ingestion workload writes 2,048 checks and updates 128 monitors. The small timing difference for 32 rows is inconclusive. That SQLite implementation read each generated ID individually. Preparing that insert once per batch increased allocation counts with the tested driver, so the runtime keeps individual calls.

### Exact SQLite keys and relationship loading

The following measurements compare native at `91eb065` with the next revision on the same machine. Each binary ran six samples in alternating order. SQLite insert samples ran for 500 ms each, ingestion used 28 iterations per sample, and reads ran for 360 ms each. PostgreSQL and MySQL reads used 256 iterations per sample.

| Workload | Previous time | New time | Previous bytes/op | New bytes/op |
|---|---:|---:|---:|---:|
| SQLite exact insert of 32 | 172.27 µs | 104.73 µs | 39,992 | 28,050 |
| SQLite ingestion with exact IDs | 19.18 ms | 5.27 ms | 2,016,456 | 988,369 |
| SQLite preload of 32 parents | 112.22 µs | 108.42 µs | 39,205 | 29,899 |
| SQLite nested page | 386.43 µs | 386.42 µs | 101,423 | 86,235 |
| PostgreSQL nested page | 531.28 µs | 524.04 µs | 111,019 | 102,381 |
| MySQL nested page | 923.52 µs | 983.02 µs | 112,269 | 90,034 |

This earlier SQLite implementation performed one insert per row. For eligible batches, one schema check lets the runtime read each subsequent key from the insert result. The first row and tables without a verified [rowid alias](https://www.sqlite.org/lang_createtable.html#rowid) use `RETURNING`. The ingestion fixture writes 2,048 checks and updates 128 monitor statuses. Single inserts stayed near 5.9 µs.

For relationship loads, adjacent child rows can share the scan buffer. Interleaved children use a separate buffer that preserves their order for each parent. The clearest gain was fewer allocated bytes. Eight longer MySQL samples per binary at 1,536 iterations reversed the timing difference, from 1.148 ms to 1.126 ms, with the same reduction in memory. Treat the latency result as inconclusive.

Run the exact-ID workloads against both revisions from the repository root.

```sh
go -C benchmarks test -run '^$' -bench '^BenchmarkDatabase$/db=sqlite/op=(insert32_bulk|insert1)$/api=native$' -cpu=4 -benchmem -benchtime=500ms -count=6 .
go -C benchmarks test -run '^$' -bench '^BenchmarkAtomicIngestion$/sqlite/native_exact$' -cpu=4 -benchmem -benchtime=28x -count=6 .
```

## Concurrent requests

Eight workers shared four connections. Lookups used five samples of 4,096 operations. Mixed traffic used three samples of 1,024 operations, with one transaction updating two counters per eight requests and five-row snapshots for the rest. Each cell shows operations/s and p95 in microseconds. The mixed native harness counts logical single-statement operations through an observer, while the other paths count calls through the benchmark pool. All verify final bucket totals and pool release.

| Engine | Workload | SQL | GORM | GoForj | Native |
|---|---|---:|---:|---:|---:|
| SQLite | Lookup | 244,635 / 69 | 194,101 / 92 | 205,293 / 86 | 241,825 / 70 |
| SQLite | Mixed | 53,991 / 246 | 48,259 / 344 | 46,848 / 323 | 46,777 / 293 |
| PostgreSQL | Lookup | 25,866 / 588 | 24,911 / 601 | 25,472 / 587 | 25,534 / 583 |
| PostgreSQL | Mixed | 15,952 / 1,082 | 14,392 / 1,284 | 12,827 / 1,379 | 13,538 / 1,370 |
| MySQL | Lookup | 13,543 / 1,119 | 13,247 / 1,146 | 11,874 / 1,286 | 9,747 / 1,639 |
| MySQL | Mixed | 7,656 / 2,157 | 6,476 / 2,720 | 7,806 / 2,163 | 8,164 / 2,007 |

### Repeated MySQL lookups with prepared statements

The [pool scope](SESSIONS.md) lets workers reuse a statement after the first lookup. These medians use six samples of 8,192 operations per client, reversing client order between samples. Eight workers shared four connections. Each client warmed up with one lookup. Hand-written SQL used `pool.PrepareContext` for the prepared control. The plain GORM and GoForj controls used their default settings.

| MySQL client | Operations/s | p95 | Allocations/op |
|---|---:|---:|---:|
| SQL | 13,559 | 1.095 ms | 31 |
| GORM | 11,564 | 1.402 ms | 77 |
| GoForj on GORM | 13,025 | 1.177 ms | 78 |
| Native | 11,365 | 1.685 ms | 40 |
| SQL prepared | 29,600 | 0.498 ms | 28 |
| Native prepared | 28,885 | 0.504 ms | 38 |

Reuse accounted for most of the improvement. Plain native remained slower than the other plain clients here. Prepared native reached 97.6% of prepared SQL throughput. Measure with the intended driver and pool settings before choosing a cache budget. Opening a new scope per lookup discards the benefit.

```sh
./scripts/test-mysql -run '^$' -bench '^BenchmarkConcurrentLookup$/mysql/' -benchmem -cpu=4 -count=6 -benchtime=8192x ./benchmarks
```

## Monitor ingestion

The [ingestion fixture](benchmarks/ingestion_test.go) writes 2,048 checks and updates 128 monitor statuses within caller transaction control. Each median below is milliseconds per operation from three short samples of four iterations. Compare equivalent key contracts. Plain GORM retrieves IDs, while the SQL control skips them. No-ID and exact modes include different numbers of statements.

| Engine | SQL | GORM | GoForj direct | Native no IDs | GoForj exact | Native exact |
|---|---:|---:|---:|---:|---:|---:|
| SQLite | 3.07 | 4.43 | 3.32 | 3.11 | 29.05 | 19.81 |
| PostgreSQL | 4.58 | 6.52 | 3.83 | 6.56 | 18.22 | 23.98 |
| MySQL | 11.79 | 9.43 | 7.11 | 8.96 | 249.21 | 270.90 |

### MySQL exact IDs on a dedicated writer

[BenchmarkMySQLKeys](benchmarks/mysql_test.go) compares the same native calls on three pools. At this checkpoint, the ordinary pool prepared one insert and executed it per row. The second pool enables `multiStatements` and `interpolateParams` alone. The third adds [MySQLBatchConnector](mysql.go), which sends up to 128 statements per command and reads every result. All three return exact keys.

| Workload | Ordinary | Flags only | Connector | Allocations/op, ordinary to connector | Bytes/op, ordinary to connector |
|---|---:|---:|---:|---:|---:|
| 32 monitors | 2.846 ms | 2.812 ms | 0.455 ms | 319 to 116 | 20,092 to 26,620 |
| 2,048 checks and 128 status updates | 164.11 ms | 164.99 ms | 15.64 ms | 14,545 to 2,671 | 582,348 to 681,934 |

The connector reduced the insert commands from 2,048 to 16 for the larger workflow. It still asks MySQL to execute 2,048 inserts. Larger SQL and argument buffers cost more bytes per operation. If callers discard keys, use `InsertManyWithoutIDs` to send multi-row inserts instead.

These are separate measurements from the table above. On an Apple M4 Max with Go 1.27.5, four CPUs and MySQL 8.4.13 in Docker, each workload ran six samples per pool. Pool order alternated forward and backward on the same server. Each sample used 160 iterations for 32 monitors and five iterations for ingestion. The table reports medians. To run one sample per pool, use the following commands.

```sh
./scripts/test-mysql -run '^$' -bench '^BenchmarkMySQLKeys$/insert32/' -benchmem -cpu=4 -benchtime=160x ./benchmarks
./scripts/test-mysql -run '^$' -bench '^BenchmarkMySQLKeys$/ingest2048/' -benchmem -cpu=4 -benchtime=5x ./benchmarks
```

## Failure counts on a monitor page

[BenchmarkFailureReport](benchmarks/report_test.go) compares the two generated backends on the same page of 32 monitors. The fixture contains 128 monitors with three checks each and an index on the monitor ID. The first monitor has no failures. Each cell shows median microseconds per page and allocations per page across three samples of 200 iterations.

| Engine | GoForj on GORM | Native |
|---|---:|---:|
| SQLite | 61.2 µs, 266 allocations | 56.6 µs, 167 allocations |
| PostgreSQL | 189.1 µs, 237 allocations | 164.2 µs, 136 allocations |
| MySQL | 264.3 µs, 235 allocations | 244.7 µs, 132 allocations |

Run the SQLite comparison from the repository root. The server scripts accept the same benchmark flags with `./benchmarks` as the final argument.

```sh
go -C benchmarks test -run '^$' -bench '^BenchmarkFailureReport$' -benchmem -cpu=4 -count=3 -benchtime=200x .
```

A separate local SQLite experiment used 4,096 checks and an index on monitor ID and status. It compared identical ordered results for 32 enabled monitors over seven samples of 800 iterations. Reading the page and then merging a second grouped query took 105.8 µs and 321 allocations per page. Native `ProjectWith` took 48.5 µs and 167 allocations. The equivalent correlated count took 46.1 µs with sqlc and 55.1 µs with plain GORM. The different index and data distribution make this a separate comparison. The repository benchmark above uses the smaller shared fixture.

## Session overhead

This smoke comparison uses one lookup on an existing transaction, a before hook that checks cancellation, or a cache of four statements. Values are microseconds per operation over three samples of four iterations, including the first prepare. The short sample cannot establish steady-state savings.

| Engine | Plain | Before hook | Prepared |
|---|---:|---:|---:|
| SQLite | 19.3 | 18.7 | 14.8 |
| PostgreSQL | 322.0 | 237.7 | 271.7 |
| MySQL | 1277.1 | 717.6 | 525.2 |

## CPU, heap and build size

Three fresh processes per client ran 60,000 SQLite lookups and 60,000 updates each. Median combined user and system time, including startup, was 1.39 s for SQL, 2.17 s for GORM, 2.03 s for GoForj and 1.68 s for native.

After 2,048 nested SQLite graph reads, one sampled in-use heap profile per client reported 858, 133, 894 and 146 kB respectively. Driver initialization and runtime allocations dominated these profiles. Do not interpret a single retained-heap sample as a per-query saving. Use the allocation columns above for sustained allocation pressure.

Two stripped SQLite programs opened one pool and looked up one monitor. The native binary used 11 linked modules and 6.09 MB. The GoForj on GORM binary used 18 modules and 13.63 MB. Four warm builds each had median times of 100 ms and 132 ms respectively. The root module itself has zero requirements. The sample binary includes its driver.

## Reproduce the main comparisons

Run these commands at the repository root. For alternating samples, select one client at a time with a benchmark filter such as `^BenchmarkDatabase$/^db=sqlite$/^op=.*/^api=native$` and use a count of one. Run SQL, GORM, GoForj and native, then reverse the order. Repeat with GORM, SQL, native and GoForj, then with GoForj, native, GORM and SQL. Reverse each order for its second pass. Replace the SQLite invocation with `./scripts/test-postgres` or `./scripts/test-mysql` and a final `./benchmarks` package argument for the server cases. See the [benchmark suite](benchmarks/README.md) for the workload definitions.

```sh
go -C benchmarks test -run '^$' -bench '^BenchmarkDatabase$' -benchmem -cpu=4 -count=6 -benchtime=96x .
go -C benchmarks test -run '^$' -bench '^BenchmarkConcurrentLookup$' -benchmem -cpu=4 -count=5 -benchtime=4096x .
go -C benchmarks test -run '^$' -bench '^BenchmarkMonitorTraffic$/sqlite/.*/8w-4c' -benchmem -cpu=4 -count=3 -benchtime=1024x .
go -C benchmarks test -run '^$' -bench '^Benchmark(AtomicIngestion|NativeSession)$' -benchmem -cpu=4 -count=3 -benchtime=4x .
./scripts/test-postgres -run '^$' -bench '^BenchmarkDatabase$/db=postgres' -benchmem -cpu=4 -count=6 -benchtime=96x ./benchmarks
```
