# Isolated client measurements

- Current 2424bf8daa051ba3c5981132e8ea1d7b9c20b695
- Base c04c6bd082dbcc4988f1ef7368e4695065627308
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 2424bf8daa051ba3c5981132e8ea1d7b9c20b695
- Apple M4 Max
- Field-only consumer (current) median 1.048 s, 25,906,696 archive bytes
- Field-only consumer (base) median 1.059 s, 25,902,878 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 662.4 | 2,130.5 | 896.1 | 892.9 | 12/12 | 36 / 14 |
| Read/rows-10 | 1,930.0 | 5,866.0 | 2,210.5 | 2,208.0 | 12/12 | 90 / 18 |
| Read/rows-100 | 11,812.5 | 47,894.5 | 12,975.0 | 12,732.5 | 12/12 | 634 / 21 |
| Read/rows-1000 | 93,154.0 | 410,613.0 | 99,783.5 | 98,036.0 | 12/12 | 6039 / 25 |
| Read/rows-10000 | 1,337,316.5 | 4,640,809.0 | 1,440,545.0 | 1,380,811.5 | 12/12 | 60086 / 35 |
| Read/graph-2x1 | 3,222.0 | 15,602.0 | 4,161.0 | 4,060.5 | 12/12 | 262 / 34 |
| Read/graph-2x4 | 5,961.0 | 27,301.0 | 6,377.5 | 6,387.0 | 12/12 | 431 / 35 |
| Read/graph-2x16 | 16,395.5 | 68,339.5 | 15,980.5 | 16,039.0 | 12/12 | 1114 / 37 |
| Read/graph-3x1 | 4,957.5 | 27,739.5 | 6,579.0 | 6,651.0 | 12/12 | 462 / 52 |
| Read/graph-3x4 | 25,973.5 | 108,991.5 | 22,483.0 | 22,333.0 | 12/12 | 1850 / 60 |
| Read/graph-3x16 | 234,166.5 | 1,024,847.5 | 216,078.5 | 214,829.5 | 12/12 | 20432 / 67 |
| Build/filter | n/a | 1,191.5 | 359.9 | 357.3 | 12/12 | 44 / 2 |
| Build/relationships | n/a | 192.1 | 131.0 | 129.4 | 12/12 | 6 / 2 |
| Build/projection | n/a | 1,702.5 | 978.1 | 925.8 | 12/12 | 36 / 16 |
| Build/join | n/a | 2,816.0 | 1,409.0 | 1,369.0 | 12/12 | 59 / 25 |
| Dispatch/lookup | 663.0 | 2,349.0 | 998.8 | 991.2 | 12/12 | 52 / 13 |
| Dispatch/update | 128.7 | 1,785.0 | 521.0 | 515.0 | 12/12 | 44 / 8 |
| Parallel/lookup | 424.9 | 1,169.0 | 552.3 | 556.9 | 12/12 | 52 / 12 |
| Parallel/read-update | 644.5 | 2,323.5 | 990.5 | 1,024.0 | 12/12 | 96 / 20 |
