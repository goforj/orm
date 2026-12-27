# Isolated client measurements

- Current b989f1c5506096d55016bdcb0138a799a691b8cd
- Base d4f743a9d268150e9c9e3f16f0277098c790cba6
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness b989f1c5506096d55016bdcb0138a799a691b8cd
- Apple M4 Max
- Field-only consumer (current) median 0.960 s, 23,862,368 archive bytes
- Field-only consumer (base) median 1.001 s, 23,852,212 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 685.0 | 2,382.5 | 1,087.7 | 982.9 | 6/6 | 36 / 14 |
| Read/rows-10 | 2,219.0 | 6,067.0 | 2,430.0 | 2,321.0 | 6/6 | 90 / 18 |
| Read/rows-100 | 12,561.5 | 48,643.0 | 13,669.5 | 12,894.5 | 6/6 | 634 / 21 |
| Read/rows-1000 | 95,821.0 | 443,865.0 | 99,437.5 | 98,184.0 | 6/6 | 6040 / 25 |
| Read/rows-10000 | 1,221,003.0 | 4,619,275.5 | 1,318,061.5 | 1,283,972.5 | 6/6 | 60081.5 / 35 |
| Read/graph-2x1 | 3,267.0 | 16,880.0 | 4,679.5 | 4,242.5 | 6/6 | 262 / 36 |
| Read/graph-2x4 | 6,377.0 | 28,732.5 | 6,828.0 | 6,200.0 | 6/6 | 431 / 37 |
| Read/graph-2x16 | 16,634.5 | 70,039.0 | 16,271.0 | 16,056.0 | 6/6 | 1114 / 39 |
| Read/graph-3x1 | 4,966.5 | 27,862.0 | 7,173.5 | 6,853.0 | 6/6 | 462 / 57 |
| Read/graph-3x4 | 25,930.0 | 109,546.0 | 22,951.5 | 22,944.5 | 6/6 | 1850 / 62 |
| Read/graph-3x16 | 237,569.0 | 1,042,019.0 | 214,964.0 | 207,215.5 | 6/6 | 20432 / 69 |
| Build/filter | n/a | 1,273.0 | 587.9 | 584.9 | 6/6 | 44 / 6 |
| Build/relationships | n/a | 223.1 | 151.9 | 149.8 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,787.5 | 984.6 | 1,036.1 | 6/6 | 36 / 17 |
| Build/join | n/a | 2,936.5 | 1,496.5 | 1,534.5 | 6/6 | 59 / 25 |
| Dispatch/lookup | 658.2 | 2,494.0 | 1,214.0 | 1,123.5 | 6/6 | 52 / 15 |
| Dispatch/update | 130.1 | 1,922.0 | 654.0 | 658.2 | 6/6 | 44 / 8 |
| Parallel/lookup | 463.6 | 1,244.5 | 607.1 | 654.8 | 6/6 | 52 / 14 |
| Parallel/read-update | 701.9 | 2,642.0 | 1,094.5 | 1,119.0 | 5/6 | 96 / 22 |
