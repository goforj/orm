# Isolated client measurements

- Current ddbd45bd0a80ce726147095819f38a2d88b6e20e (working tree changes)
- Base 632704f3a6a38eb98cce6436d6cee6689fd2470e
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms each, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Apple M4 Max

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 700.6 | 2,666.5 | 962.1 | 928.6 | 6/6 | 36 / 17 |
| Read/rows-10 | 2,127.5 | 6,107.0 | 2,386.0 | 2,206.5 | 5/6 | 90 / 21 |
| Read/rows-100 | 12,452.0 | 48,235.5 | 12,903.0 | 12,452.5 | 6/6 | 634 / 24 |
| Read/rows-1000 | 93,202.5 | 422,308.0 | 95,664.0 | 94,093.0 | 6/6 | 6040 / 28 |
| Read/rows-10000 | 1,257,005.5 | 4,585,687.5 | 1,284,488.5 | 1,273,549.0 | 6/6 | 60079.5 / 36 |
| Read/graph-2x1 | 3,371.0 | 16,033.5 | 4,474.5 | 4,001.5 | 6/6 | 262 / 45 |
| Read/graph-2x4 | 6,092.0 | 28,159.0 | 6,809.0 | 6,439.0 | 6/6 | 431 / 46 |
| Read/graph-2x16 | 16,824.5 | 69,163.5 | 17,023.0 | 16,251.5 | 6/6 | 1114 / 48 |
| Read/graph-3x1 | 5,020.5 | 28,752.0 | 7,391.5 | 7,404.5 | 6/6 | 462 / 74 |
| Read/graph-3x4 | 27,033.5 | 109,552.0 | 23,844.5 | 23,180.0 | 6/6 | 1850 / 78 |
| Read/graph-3x16 | 243,511.5 | 1,053,827.5 | 229,330.0 | 236,502.0 | 6/6 | 20433 / 84 |
| Build/filter | n/a | 1,264.0 | 531.5 | 712.1 | 6/6 | 44 / 8 |
| Build/relationships | n/a | 205.9 | 435.9 | 561.5 | 0/6 | 6 / 8 |
| Build/projection | n/a | 1,737.5 | 1,001.5 | 1,160.5 | 6/6 | 36 / 20 |
| Build/join | n/a | 2,867.5 | 1,403.5 | 1,624.5 | 6/6 | 59 / 27 |
| Dispatch/lookup | 665.5 | 2,430.5 | 1,106.5 | 1,151.5 | 6/6 | 52 / 20 |
| Dispatch/update | 130.6 | 1,889.5 | 530.9 | 628.1 | 6/6 | 44 / 14 |
| Parallel/lookup | 449.6 | 1,310.5 | 564.5 | 691.9 | 6/6 | 52 / 20 |
| Parallel/read-update | 655.7 | 2,556.0 | 895.6 | 935.0 | 6/6 | 96 / 34 |
