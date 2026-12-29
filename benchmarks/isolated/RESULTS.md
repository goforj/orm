# Isolated client measurements

- Current d13c1aaa6d3a0e986353870a6777689135e4f7b4
- Base 3c344e7b81a7fd82d2806f815d313045a8414b7a
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness d13c1aaa6d3a0e986353870a6777689135e4f7b4
- Apple M4 Max
- Field-only consumer (current) median 1.051 s, 25,899,082 archive bytes
- Field-only consumer (base) median 1.058 s, 25,751,432 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 668.6 | 2,181.5 | 934.6 | 938.0 | 12/12 | 36 / 14 |
| Read/rows-10 | 1,917.0 | 5,909.5 | 2,196.0 | 2,293.5 | 12/12 | 90 / 18 |
| Read/rows-100 | 11,852.0 | 47,448.5 | 13,226.5 | 13,303.5 | 12/12 | 634 / 21 |
| Read/rows-1000 | 91,741.0 | 412,623.5 | 98,304.5 | 100,264.0 | 12/12 | 6039.5 / 25 |
| Read/rows-10000 | 1,332,903.0 | 4,643,556.5 | 1,395,847.0 | 1,432,082.0 | 12/12 | 60086.5 / 35 |
| Read/graph-2x1 | 3,207.0 | 15,615.0 | 4,044.0 | 4,108.0 | 12/12 | 262 / 34 |
| Read/graph-2x4 | 5,826.0 | 27,744.5 | 6,335.5 | 6,297.0 | 12/12 | 431 / 35 |
| Read/graph-2x16 | 16,536.5 | 68,108.0 | 16,237.0 | 16,114.0 | 12/12 | 1114 / 37 |
| Read/graph-3x1 | 5,001.5 | 27,910.5 | 6,867.5 | 6,624.5 | 12/12 | 462 / 52 |
| Read/graph-3x4 | 26,651.0 | 110,943.5 | 22,934.0 | 22,583.5 | 12/12 | 1850 / 60 |
| Read/graph-3x16 | 235,560.5 | 1,030,805.5 | 218,868.5 | 217,724.5 | 12/12 | 20432 / 67 |
| Build/filter | n/a | 1,209.0 | 361.4 | 377.4 | 12/12 | 44 / 2 |
| Build/relationships | n/a | 195.9 | 131.8 | 147.2 | 12/12 | 6 / 2 |
| Build/projection | n/a | 1,698.0 | 965.5 | 928.3 | 12/12 | 36 / 16 |
| Build/join | n/a | 2,815.5 | 1,471.5 | 1,443.5 | 12/12 | 59 / 25 |
| Dispatch/lookup | 689.7 | 2,384.0 | 1,056.5 | 1,058.5 | 12/12 | 52 / 13 |
| Dispatch/update | 129.8 | 1,800.5 | 531.6 | 546.5 | 12/12 | 44 / 8 |
| Parallel/lookup | 436.6 | 1,220.0 | 615.1 | 608.8 | 12/12 | 52 / 12 |
| Parallel/read-update | 733.8 | 2,444.5 | 1,108.0 | 1,111.0 | 12/12 | 96 / 20 |
