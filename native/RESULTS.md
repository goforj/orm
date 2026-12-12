# Native backend measurements

The prototype reduced the memory needed to build and execute queries. Server latency depended on the SQL shape and the number of round trips. Retain the existing implementation while closing the compatibility gaps in the [feature review](README.md).

## Method

The reference was GoForj ORM at `8fe5f29` with GORM v1.31.2. Runs used Go 1.27.5 on an Apple M4 Max, four Go CPUs, SQLite in process, and disposable PostgreSQL and MySQL servers. Each CRUD case ran 96 operations per sample for five samples. Results compare medians against the current GoForj implementation. The test ran 10 common operations across four clients and three engines. The existing no-ID benchmark remains separate.

Models have the same scalar fields and navigation space. Static accessors in the prototype are hand-written. Both ORM paths include constructing the query. Fixture construction, opening a connection, and committing the caller transaction are outside the timed loop. A direct database/sql implementation and plain GORM ran alongside both. No application hooks ran during timing. Functional tests cover hook order and rollback separately.

## Allocated bytes per operation

| Operation | SQLite reduction | PostgreSQL reduction | MySQL reduction |
|---|---:|---:|---:|
| Single lookup | 67% | 61% | 65% |
| Single insert | 72% | 68% | 79% |
| Single update | 80% | 77% | 79% |
| List of 32 | 34% | 33% | 35% |
| List with checks | 25% | 24% | 24% |
| List with checks and notes | 30% | 29% | 28% |
| Insert 32 with exact keys | 77% | 27% | 88% |

The relationship loader counts child matches before allocating one backing array with separate segments. That improvement can be evaluated in the current library independently of the native compiler.

## Time and contention

The median SQLite lookup took 13% less time, update took 29% less, and insert took 33% less. Three separate process samples each ran 60,000 lookups and 60,000 updates. Median combined user and system CPU time including startup and fixtures was 1.53 seconds for database/sql, 2.39 for GORM, 2.48 for current GoForj, and 1.68 for native.

The concurrent benchmark used eight readers and four connections, with five samples of 4,096 lookups each. Rates below are operations per second.

| Engine | SQL | GORM | Current | Native | Current p95 | Native p95 |
|---|---:|---:|---:|---:|---:|---:|
| SQLite | 285,763 | 251,076 | 238,872 | 244,197 | 71 µs | 70 µs |
| PostgreSQL | 26,549 | 24,315 | 23,707 | 23,965 | 648 µs | 630 µs |
| MySQL | 13,545 | 13,310 | 11,408 | 12,975 | 1,432 µs | 1,174 µs |

Six alternating pairs of 160 operations on each server gave mixed results. PostgreSQL single lookup changed direction compared with the short run. A broad latency claim would be premature.

- PostgreSQL generated-key batches initially took about 7.8 times as long with per-row execution. Returning indexed keys in one command reduced the gap. Native still took 494 µs versus 373 µs in paired samples. Removing the savepoint release in a diagnostic build reduced native time from 501 to 386 µs in a separate comparison. The prototype keeps cleanup because a caller transaction can live much longer than the operation.
- MySQL list reads took 110 µs versus 196 µs in the paired run. In a separate native-only comparison, rendering a validated integer limit took 119 µs and binding that same limit took 210 µs. This explains much of the difference for a query with no other parameters. Test that change in isolation before attributing the gain to backend selection.

## Build footprint

Two stripped SQLite binaries each opened the database and invoked one monitor lookup. The native sample linked 11 modules and occupied 6.00 MB. The current sample linked 18 and occupied 13.63 MB. Four warm builds per sample had medians of 97 ms and 144 ms respectively. These values depend on which methods, drivers, and generated models the linker retains. They do not predict the saving for a complete application. The repository module still declares the existing dependencies.

## Next experiment

Port the existing model generator to a temporary native target. Compare the same generated app, including tenant scope propagation, soft deletes, compound keys, hooks, typed changes, nested limits, and application transactions. Keep cross-shard transactions out of scope. Require a real topology test before offering replica routing as a supported production feature.
