# Compare SQLite read APIs

Run `go run . -out report.json` here to measure point reads, 20-post lists and two-column projections. The clients use the same [blog fixture](../fixture.sql), a file per sample and a single connection with SQLite WAL and synchronous NORMAL. Go 1.27 and a C compiler are required.

Each client runs ten samples of 1,000 operations per workload. The runner checks each result against the fixture after timing. The report includes individual sample averages, aggregate throughput and the 95th percentile of individual operation times. Initial query and mapper setup inside the first read counts toward that sample.

[The clients](clients.go) use GoForj typed queries, handwritten database/sql and sqlx statements, the Bob SQLite builder with StructMapper, or XORM model sessions. This suite measures only these read paths. The main SQLite chart runs in memory and has a different warmup policy.
