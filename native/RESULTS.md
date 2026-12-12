# Native backend measurements

The native runtime used fewer bytes and allocations per operation than the current GoForj backend in all 30 common cases. Latency varied. PostgreSQL exact batches and concurrent MySQL lookups are reasons to benchmark before switching. These are local measurements, not a production capacity estimate.

## Method

The existing backend was GoForj at `8fe5f29` with GORM v1.31.2. The native measurements used generated dashboard bindings during development of this branch. The host was an Apple M4 Max running Go 1.27.5 with four Go CPUs. SQLite ran in process. PostgreSQL 16 and MySQL 8.4 ran in disposable containers. The same driver and schema served all four clients on each engine. The common benchmark includes query construction and excludes setup and commit of the caller transaction.

Each cell below gives median microseconds per operation from five samples of 96 operations. The last columns compare bytes and allocations per operation for GoForj on GORM and native. The [complete samples summary](measurements.csv) includes all four clients, byte counts, allocations and latency ranges. The SQL control is hand-written for the workload. It does not implement a general ORM.

| Engine | Operation | SQL | GORM | GoForj | Native | Bytes, GoForj / native | Allocs, GoForj / native |
|---|---|---:|---:|---:|---:|---:|---:|
| SQLite | select1 | 11.5 | 16.1 | 12.3 | 12.6 | 5,330 / 1,825 | 79 / 51 |
| SQLite | select32 | 30.5 | 56.4 | 33.9 | 29.8 | 10,432 / 7,010 | 290 / 262 |
| SQLite | filtered32 | 34.3 | 61.9 | 42.1 | 39.4 | 11,221 / 7,227 | 309 / 271 |
| SQLite | preload32 | 144.7 | 211.4 | 144.6 | 120.3 | 51,529 / 38,989 | 747 / 635 |
| SQLite | nested32 | 627.2 | 1,062.7 | 846.4 | 473.6 | 142,811 / 100,911 | 2,399 / 2,124 |
| SQLite | insert1 | 17.0 | 16.5 | 15.3 | 12.1 | 6,567 / 1,975 | 98 / 46 |
| SQLite | insert32_loop | 353.9 | 479.2 | 529.9 | 548.4 | 209,824 / 63,081 | 3,183 / 1,513 |
| SQLite | insert32_bulk | 71.8 | 85.3 | 519.6 | 410.4 | 174,512 / 42,409 | 2,720 / 990 |
| SQLite | update1 | 6.7 | 11.6 | 10.7 | 20.0 | 4,587 / 984 | 70 / 28 |
| SQLite | update32 | 16.0 | 17.5 | 19.5 | 16.5 | 4,595 / 982 | 70 / 28 |
| PostgreSQL | select1 | 93.7 | 100.5 | 98.0 | 101.6 | 5,909 / 2,394 | 85 / 57 |
| PostgreSQL | select32 | 116.4 | 134.5 | 118.2 | 105.5 | 10,834 / 7,279 | 237 / 205 |
| PostgreSQL | filtered32 | 117.0 | 105.9 | 96.9 | 103.6 | 11,640 / 7,511 | 255 / 215 |
| PostgreSQL | preload32 | 279.3 | 345.5 | 285.6 | 259.3 | 52,594 / 39,967 | 602 / 488 |
| PostgreSQL | nested32 | 559.3 | 768.9 | 599.0 | 555.0 | 153,519 / 110,294 | 1,886 / 1,609 |
| PostgreSQL | insert1 | 91.3 | 96.0 | 96.3 | 96.1 | 6,942 / 2,355 | 92 / 42 |
| PostgreSQL | insert32_loop | 2,917.2 | 3,060.9 | 3,061.9 | 2,916.7 | 222,281 / 75,032 | 2,975 / 1,374 |
| PostgreSQL | insert32_bulk | 136.8 | 153.4 | 384.7 | 444.7 | 48,643 / 39,075 | 531 / 229 |
| PostgreSQL | update1 | 98.6 | 103.7 | 101.4 | 99.6 | 4,752 / 1,155 | 68 / 26 |
| PostgreSQL | update32 | 147.5 | 155.7 | 156.3 | 153.3 | 4,758 / 1,155 | 68 / 26 |
| MySQL | select1 | 184.5 | 207.2 | 193.0 | 197.7 | 5,562 / 2,054 | 79 / 51 |
| MySQL | select32 | 729.8 | 224.2 | 178.6 | 116.8 | 11,009 / 7,255 | 232 / 196 |
| MySQL | filtered32 | 220.7 | 234.3 | 227.2 | 208.6 | 11,768 / 7,653 | 249 / 209 |
| MySQL | preload32 | 506.3 | 593.8 | 535.4 | 423.0 | 54,975 / 42,176 | 595 / 477 |
| MySQL | nested32 | 998.7 | 1,209.6 | 1,040.9 | 1,003.6 | 154,122 / 111,628 | 1,866 / 1,590 |
| MySQL | insert1 | 137.4 | 158.4 | 343.9 | 146.8 | 5,843 / 1,383 | 70 / 28 |
| MySQL | insert32_loop | 7,132.6 | 5,743.7 | 5,793.8 | 5,701.6 | 186,728 / 44,075 | 2,271 / 896 |
| MySQL | insert32_bulk | 450.1 | 271.1 | 3,090.9 | 2,957.7 | 143,622 / 20,199 | 1,721 / 327 |
| MySQL | update1 | 156.3 | 174.2 | 175.8 | 194.6 | 4,680 / 1,072 | 68 / 26 |
| MySQL | update32 | 253.9 | 246.1 | 271.2 | 222.2 | 4,689 / 1,071 | 68 / 26 |

## Longer comparisons

Six alternating pairs per server used 160 operations per sample. Separate diagnostic builds changed one variable at a time. These runs used different measurement windows from the table.

- PostgreSQL exact 32-row batches took 524 µs on native and 440 µs on current GoForj. Native lost all six pairs. Omitting savepoint release in a diagnostic build reduced 540 µs to 421 µs over six samples of 220 operations. Keep the cleanup so a long caller transaction does not accumulate savepoints.
- MySQL pages of 32 took 119 µs on native and 207 µs on GoForj. In six alternating samples of 512 operations, native took 128 µs with a validated literal limit and 246 µs with a bound limit. The difference applies to the tested query with no other parameters.
- SQLite single updates reversed the initial slowdown in six pairs of 8,192 operations. Native took 5.65 µs and GoForj 8.70 µs. MySQL single updates similarly reversed in six pairs of 320 operations, at 324 µs and 397 µs. Short measurements alone were misleading.
- MySQL concurrent lookups stayed slower in six pairs of 8,192 operations. Native reached 6,402 operations/s at p95 2.57 ms versus 7,212 at 2.31 ms. Both waited for pooled connections on nearly every operation. The allocation advantage did not translate to higher throughput.

### Scalar key binding

After the main comparison, the generator stopped emitting a key adapter for scalar IDs. A follow-up SQLite run compared two native binaries against the same benchmark fixture, using commit `0908b50` as the baseline. Eight samples per binary alternated in ABBA order with Go 1.27.5, four CPUs and 400 ms per case. The median `select1` allocation count fell from 51 to 49 per lookup. Counts held at 28 for `update1`, 47 for `insert1`, 971 for `insert32_bulk` and 2,133 for `nested32`. The original table retains its measured values. The update case measures a filtered set update. MySQL's additional locking read for `UpdateOne` is outside this comparison.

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

## Monitor ingestion

The [ingestion fixture](../benchmarks/ingestion_test.go) writes 2,048 checks and updates 128 monitor statuses within caller transaction control. Each median below is milliseconds per operation from three short samples of four iterations. Compare equivalent key contracts. Plain GORM retrieves IDs, while the SQL control skips them. No-ID and exact modes include different numbers of statements.

| Engine | SQL | GORM | GoForj direct | Native no IDs | GoForj exact | Native exact |
|---|---:|---:|---:|---:|---:|---:|
| SQLite | 3.07 | 4.43 | 3.32 | 3.11 | 29.05 | 19.81 |
| PostgreSQL | 4.58 | 6.52 | 3.83 | 6.56 | 18.22 | 23.98 |
| MySQL | 11.79 | 9.43 | 7.11 | 8.96 | 249.21 | 270.90 |

## Failure counts on a monitor page

[BenchmarkFailureReport](../benchmarks/report_test.go) compares the two generated backends on the same page of 32 monitors. The fixture contains 128 monitors with three checks each and an index on the monitor ID. The first monitor has no failures. Each cell shows median microseconds per page and allocations per page across three samples of 200 iterations.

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

Two stripped SQLite programs opened one pool and looked up one monitor. The native binary used 11 linked modules and 6.09 MB. The current binary used 18 modules and 13.63 MB. Four warm builds each had median times of 100 ms and 132 ms respectively. The native module itself has zero requirements. The sample binary includes its driver.

## Reproduce the main comparisons

Run these commands at the repository root. Replace the SQLite invocation with `./scripts/test-postgres` or `./scripts/test-mysql` and a final `./benchmarks` package argument for the server cases. See the [benchmark suite](../benchmarks/README.md) for the workload definitions.

```sh
go -C benchmarks test -run '^$' -bench '^BenchmarkDatabase$' -benchmem -cpu=4 -count=5 -benchtime=96x .
go -C benchmarks test -run '^$' -bench '^BenchmarkConcurrentLookup$' -benchmem -cpu=4 -count=5 -benchtime=4096x .
go -C benchmarks test -run '^$' -bench '^BenchmarkMonitorTraffic$/sqlite/.*/8w-4c' -benchmem -cpu=4 -count=3 -benchtime=1024x .
go -C benchmarks test -run '^$' -bench '^Benchmark(AtomicIngestion|NativeSession)$' -benchmem -cpu=4 -count=3 -benchtime=4x .
./scripts/test-postgres -run '^$' -bench '^BenchmarkDatabase$/db=postgres' -benchmem -cpu=4 -count=5 -benchtime=96x ./benchmarks
```
