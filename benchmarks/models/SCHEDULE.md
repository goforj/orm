# Comparing database writes

A single commit can take longer than the ORM work in hundreds of writes. When one client runs during a burst of disk activity and the next runs on an idle disk, ordering by median time can be misleading. Keep the commit settings intact and give each client short turns on its own copy of the same data.

## How the runner shares time

For network writes, the [coordinator](turns.go) starts six workers in the round’s starting order. Each loads a separate PostgreSQL schema or MySQL or MariaDB database, warms its connection and resets the tables. Once all workers are ready, the coordinator waits 100 ms. It allows only one worker to run at a time. Each worker keeps its connection and advances its input sequence across 200 turns of five operations. Verification starts after all six workers finish timing.

The [order of turns](../internal/models/collect.go) uses translations of a six-client Williams design. Each cycle gives every client one turn. Over 24 rounds, each client takes each position 800 times. Count consecutive turns within a round, including the transition to the next cycle. Each ordered pair of different clients occurs 959 or 960 times. No client takes two turns in succession. The [schedule test](../internal/models/verify_test.go) checks these counts and the distribution within each round.

The timer stops between turns. The worker’s Go heap counters continue running. Idle connections, server background work and host load can still affect the next turn. The results describe serial work on one connection per client. They cannot predict concurrent throughput.

## Why five operations

The [pilot data](testdata/write-schedule.csv) contains all 504 samples from December 27, 2026. Each row records totals for one client, including elapsed nanoseconds, allocations, bytes, checksum and final state. The pilot used Go 1.27.5, GoForj ORM v0.10.5 and the [client versions before the driver refresh](https://github.com/goforj/orm/blob/735025f/benchmarks/models/go.mod). Each update trial used 300 operations per client, six rounds and the same durability checks as the main comparison.

For each database, divide one client’s time by another’s in each round. Calculate the sample standard deviation divided by the mean for those six ratios, repeat with the clients reversed, and take the geometric mean of the two coefficients of variation. The table summarizes all 45 client pairs across PostgreSQL, MySQL and MariaDB. It includes raw SQL. Lower percentages mean more consistent relative timings.

| Schedule | Median variation | 90th percentile |
| --- | ---: | ---: |
| A. One client at a time, including setup | 73.50% | 107.23% |
| B. Warm all clients first, then one turn each | 39.99% | 61.64% |
| C. Five operations per turn | 13.88% | 20.75% |
| D. One operation per turn | 14.78% | 25.03% |

The schedules ran in the orders ABDC, BCAD, CDBA, DACB, ABCD and DCBA. Before measuring, we required a 30% reduction in median variation from A, a lower 90th percentile and no increase above two percentage points in any database’s median. Among qualifying schedules, C had the lowest median. In a separate PostgreSQL delete check, we reversed the client order and alternated A and C for six rounds of 1,000 operations. Median variation fell from 27.05% to 13.71% and the 90th percentile fell from 73.09% to 30.20%.

Individual clients’ absolute delete times often varied more in C. The pilot rotated the same order between turns, which gave some pairs more handoffs. The published schedule balances those handoffs as described above. The pilot measures the choice of turn size. Use the actual [published samples](https://github.com/goforj/docs/blob/main/benchmarks/models/results.json) to judge the precision of a release comparison.

## When a ranking is inconclusive

Keep raw SQL as a baseline. Compare the lowest ORM median with every other ORM on the same workload. Treat the timing lead as inconclusive if any ORM’s coefficient of variation exceeds 10%, any paired variation exceeds 5%, the median advantage is less than 5% of the other ORM’s time, rounds are missing, or a paired 95% interval includes equality or favors the other ORM. Keep all samples and show the medians even when the ranking is inconclusive.
