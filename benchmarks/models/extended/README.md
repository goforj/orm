# Extended SQLite benchmarks

This standalone module compares the published `goforj.dev/orm v0.10.0` with sqlc-generated code and handwritten SQL. It writes a verified JSON report for batch writes, irregular relationships, and concurrent pool traffic.

## Commands

Run commands from `benchmarks/models/extended`. Running the checked-in clients requires Go 1.27 and a C compiler for `go-sqlite3`. Regeneration also requires the `sqlite3` CLI.

```sh
make test
make run SAMPLES=5 ITERATIONS=20 OUT=report.json
```

`make test` verifies all 76 client and workload combinations. The runner writes `report.json` after every operation passes verification. An error leaves the previous report unchanged. Reports are ignored by Git.

To measure local ORM changes on the same fixtures, run `make bench-local SAMPLES=5`. The target uses a temporary module file and leaves the published version pin and report unchanged. It checks the fixture results before timing lookups, many-to-many loads and upserts. Only the `find_cached` case enables the shared statement cache.

Run the race detector and static analysis separately.

```sh
go test -race ./...
go vet ./...
```

Regenerate both clients after changing the SQL or schema.

```sh
make generate
```

`generate.sh` installs sqlc v1.31.1 and ormgen v0.6.1 into a temporary directory. It creates a temporary database from `schema.sql`, regenerates both clients, and runs the ormgen freshness check. Set `SQLC` and `ORMGEN` to absolute executable paths to reuse those versions. The script checks the sqlc version.

Both generators read [namedsql/statements.sql](namedsql/statements.sql). Edit that file or [schema.sql](schema.sql), then regenerate. The sqlc configuration is [sqlc.yaml](sqlc.yaml). Do not edit either client's generated Go files.

## Clients

| ID | Execution |
| --- | --- |
| `orm` | Typed fluent model queries, native batch APIs, and typed relationship paths. |
| `orm_sql` | ormgen-generated SQL methods through ORM sessions. |
| `sqlc` | sqlc-generated SQL methods through `database/sql`. |
| `sql` | Handwritten SQL, scanning, and relationship attachment. |

`orm_sql` and `sqlc` use the same SQL source. The SQL clients use JSON-to-row inserts and upserts, including JSON encoding in the timed operation. The native ORM client uses its batch API. It can group inserts into chunks and executes upserts in input order, one row at a time. Compare these as complete application workloads. Their results do not isolate wrapper overhead.

Named ORM SQL writes include ORM session transaction behavior. Each batch is atomic for every client. Generated-key operations return the generated keys and verify each key against its persisted name. No-key operations verify persisted values and confirm that the input records retain zero IDs.

## Workloads

| ID | Operation |
| --- | --- |
| `insert_keys` | Insert 100 or 1,000 rows and retrieve verified generated keys. |
| `insert_no_keys` | Insert 100 or 1,000 rows without key readback. |
| `upsert` | Replace the status on 100 or 1,000 existing unique names. |
| `update` | Update the status for a range of 100 or 1,000 rows in one statement. |
| `relationship_empty` | Load one root with no children. |
| `relationship_skew_three_levels` | Load 128 children, with all 256 grandchildren under one child. |
| `relationship_large_three_levels` | Load 1,000 children and one grandchild per child. |
| `relationship_many_to_many` | Load two roots with 128 and 192 memberships, including 65 shared targets. |
| `projection` | Read only the ID and name for 1,000 child rows. |
| `pool_find` | Read individual records with 1, 4, or 8 workers and matching pool sizes. |
| `pool_mixed` | Update on the first of every ten operations per worker, then read on the other operations. |

Short mixed samples can have a write fraction above 10 percent. The report records actual read and write operation counts. Each worker updates its own row, and the runner verifies each final persisted status. All workers share the database and connection pool.

## Timing and verification

Each sample uses a new local SQLite file with WAL, `synchronous=NORMAL`, and a 5,000 ms busy timeout. Every pool connection is opened before timing, and its busy timeout is checked. Fixture creation, connection setup, full preflight verification, and subsequent correctness checks are excluded from measured operation time.

The full preflight checks every batch path and complete relationship and projection outputs for all clients. The measurement loop includes input construction, JSON encoding where used, query execution, result materialization, and write commit. The runner verifies persistence outside timing. Concurrent result checks run after the workers stop.

There is no per-case warmup. Initial statement compilation is included. Client order rotates between workloads. Operating-system caches, CPU temperature, and background activity are uncontrolled. Run the suite without competing benchmarks and inspect the individual sample values before interpreting small differences. One-sample runs are smoke checks.

## JSON contract

The top-level object has `schema_version: 1`, `generated_at`, `environment`, `methodology`, `unsupported`, and `results`. The environment records the actual SQLite and Go versions, pinned client versions, CPU count, runtime concurrency, sample count, and iterations per worker.

Each result contains these fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `workload`, `client`, `strategy` | String | Workload identity, client identity, and execution strategy. |
| `batch_size` | Integer | Rows per batch, or zero when not applicable. |
| `workers`, `pool_size`, `samples` | Integer | Concurrency and independent sample counts. |
| `operations` | Integer | Total complete operations across all workers and samples. |
| `read_operations`, `write_operations` | Integer | Counts whose sum equals `operations`. |
| `ns_per_op` | Number | Total measured nanoseconds divided by `operations`. |
| `throughput_ops_s` | Number | Total operations divided by total measured seconds. |
| `p95_ns` | Integer | Nearest-rank p95 of observed individual operation durations. |
| `sample_ns_per_op` | Number array | Untrimmed per-sample measured time divided by its operation count. |
| `checksum` | Integer | Compact output checksum checked for agreement across clients by the executable tests. |
| `verified` | Boolean | True only after output and persistence verification succeed. |

Sequential throughput excludes correctness checks between operations. Concurrent throughput uses elapsed wall-clock time for all workers. Concurrent p95 includes time waiting for a pool connection or SQLite writer access. It does not equal wall-clock time per operation when workers overlap.

One operation means one batch, one complete relationship graph, one projection query, or one pool operation. Multiply batch operations per second by `batch_size` for rows per second. Keep latency and throughput displays separate, and retain the strategy labels beside comparisons. No significance test, allocation measurement, remote database result, or explicit retry policy is included.
