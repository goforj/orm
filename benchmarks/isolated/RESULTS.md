# Isolated client measurements

- Current 1d715f38e95b260c84e16dcf33bfc4fa0e77776c
- Base fbe518f153d21139393ea7f74b66d5671ac348ca
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness b1cd2b6fef7983006aaefc59422fe9866d7fd0f8
- Apple M4 Max
- Field-only consumer (current) median 0.906 s, 23,608,060 archive bytes
- Field-only consumer (base) median 0.930 s, 23,580,688 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 657.2 | 2,071.5 | 962.3 | 955.0 | 6/6 | 36 / 17 |
| Read/rows-10 | 1,888.0 | 5,669.5 | 2,224.5 | 2,178.5 | 6/6 | 90 / 21 |
| Read/rows-100 | 11,236.0 | 47,137.5 | 12,423.0 | 12,303.0 | 6/6 | 634 / 24 |
| Read/rows-1000 | 89,705.0 | 406,658.5 | 96,412.0 | 94,037.5 | 6/6 | 6039 / 28 |
| Read/rows-10000 | 1,307,171.0 | 4,587,075.0 | 1,291,149.0 | 1,293,454.0 | 6/6 | 60086 / 36 |
| Read/graph-2x1 | 2,988.5 | 14,463.0 | 4,076.5 | 4,013.0 | 6/6 | 262 / 43 |
| Read/graph-2x4 | 5,677.5 | 26,883.0 | 6,397.0 | 6,285.5 | 6/6 | 431 / 44 |
| Read/graph-2x16 | 15,493.5 | 66,465.0 | 16,269.5 | 15,917.0 | 6/6 | 1114 / 46 |
| Read/graph-3x1 | 4,642.5 | 25,367.5 | 6,729.5 | 6,484.5 | 6/6 | 462 / 68 |
| Read/graph-3x4 | 25,758.5 | 109,011.5 | 23,394.5 | 22,373.0 | 6/6 | 1849.5 / 72 |
| Read/graph-3x16 | 227,122.0 | 1,001,152.0 | 228,656.0 | 229,109.0 | 6/6 | 20432 / 78 |
| Build/filter | n/a | 1,162.5 | 579.0 | 577.1 | 6/6 | 44 / 8 |
| Build/relationships | n/a | 184.1 | 142.2 | 143.1 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,580.5 | 951.9 | 952.5 | 6/6 | 36 / 20 |
| Build/join | n/a | 2,664.0 | 1,379.0 | 1,387.0 | 6/6 | 59 / 27 |
| Dispatch/lookup | 646.1 | 2,269.0 | 1,119.0 | 1,138.5 | 6/6 | 52 / 20 |
| Dispatch/update | 126.8 | 1,732.5 | 577.4 | 574.2 | 6/6 | 44 / 14 |
| Parallel/lookup | 410.9 | 1,138.0 | 527.8 | 552.7 | 6/6 | 52 / 20 |
| Parallel/read-update | 621.7 | 2,292.0 | 819.3 | 870.7 | 6/6 | 96 / 34 |
