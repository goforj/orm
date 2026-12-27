# Isolated client measurements

- Current e3b04f399c644a1cce4b247740729c0c3a86d670
- Base b989f1c5506096d55016bdcb0138a799a691b8cd
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness e3b04f399c644a1cce4b247740729c0c3a86d670
- Apple M4 Max
- Field-only consumer (current) median 0.925 s, 24,022,948 archive bytes
- Field-only consumer (base) median 0.930 s, 23,862,086 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 646.5 | 2,124.0 | 930.2 | 937.0 | 6/6 | 36 / 14 |
| Read/rows-10 | 1,877.0 | 5,611.5 | 2,168.0 | 2,228.0 | 6/6 | 90 / 18 |
| Read/rows-100 | 11,564.5 | 47,853.5 | 12,814.5 | 12,636.5 | 6/6 | 634 / 21 |
| Read/rows-1000 | 91,008.5 | 411,556.0 | 96,629.5 | 96,033.5 | 6/6 | 6040 / 25 |
| Read/rows-10000 | 1,264,220.5 | 4,543,343.5 | 1,408,885.0 | 1,301,855.5 | 6/6 | 60084 / 35 |
| Read/graph-2x1 | 3,037.0 | 14,693.5 | 4,075.0 | 4,343.5 | 6/6 | 262 / 36 |
| Read/graph-2x4 | 5,589.0 | 27,053.5 | 6,212.0 | 6,200.0 | 6/6 | 431 / 37 |
| Read/graph-2x16 | 15,877.0 | 67,866.0 | 15,271.5 | 15,026.5 | 6/6 | 1114 / 39 |
| Read/graph-3x1 | 4,773.5 | 26,022.0 | 6,806.5 | 6,686.0 | 6/6 | 462 / 57 |
| Read/graph-3x4 | 25,841.0 | 107,218.5 | 21,914.5 | 22,081.5 | 6/6 | 1850 / 62 |
| Read/graph-3x16 | 227,939.5 | 1,013,769.5 | 204,647.5 | 206,776.5 | 6/6 | 20432 / 69 |
| Build/filter | n/a | 1,171.5 | 526.0 | 577.5 | 6/6 | 44 / 5 |
| Build/relationships | n/a | 189.9 | 147.6 | 147.4 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,593.0 | 935.2 | 941.3 | 6/6 | 36 / 17 |
| Build/join | n/a | 2,639.5 | 1,411.0 | 1,449.0 | 6/6 | 59 / 25 |
| Dispatch/lookup | 637.9 | 2,253.0 | 1,068.5 | 1,083.0 | 6/6 | 52 / 15 |
| Dispatch/update | 126.8 | 1,730.5 | 615.3 | 630.0 | 6/6 | 44 / 8 |
| Parallel/lookup | 422.5 | 1,150.0 | 546.5 | 560.4 | 6/6 | 52 / 14 |
| Parallel/read-update | 620.2 | 2,340.5 | 1,037.0 | 1,022.0 | 6/6 | 96 / 22 |
