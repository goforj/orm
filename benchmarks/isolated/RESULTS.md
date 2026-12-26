# Isolated client measurements

- Current d95012d4912ffd83382c7afa023ba12a55ea9266
- Base 7dbe8f81b874c62c602c8d467442b519fa72d009
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness d95012d4912ffd83382c7afa023ba12a55ea9266
- Apple M4 Max
- Field-only consumer (current) median 0.947 s, 23,730,104 archive bytes
- Field-only consumer (base) median 0.965 s, 23,698,108 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 659.5 | 2,191.0 | 965.7 | 972.2 | 6/6 | 36 / 15 |
| Read/rows-10 | 1,935.5 | 5,816.5 | 2,252.0 | 2,241.0 | 6/6 | 90 / 19 |
| Read/rows-100 | 11,949.5 | 48,488.0 | 13,064.0 | 13,170.5 | 6/6 | 634 / 22 |
| Read/rows-1000 | 92,497.5 | 417,725.0 | 97,796.0 | 99,447.5 | 6/6 | 6040 / 26 |
| Read/rows-10000 | 1,324,239.5 | 4,627,341.5 | 1,254,115.0 | 1,339,871.0 | 6/6 | 60085 / 34 |
| Read/graph-2x1 | 3,103.0 | 15,288.0 | 4,130.5 | 4,288.5 | 6/6 | 262 / 39 |
| Read/graph-2x4 | 5,700.5 | 27,579.0 | 6,246.0 | 6,402.5 | 6/6 | 431 / 40 |
| Read/graph-2x16 | 16,208.0 | 69,665.5 | 15,984.0 | 16,156.0 | 6/6 | 1114 / 42 |
| Read/graph-3x1 | 5,025.0 | 28,607.5 | 6,980.0 | 7,127.0 | 6/6 | 462 / 62 |
| Read/graph-3x4 | 26,147.0 | 110,973.5 | 22,598.0 | 22,825.5 | 6/6 | 1850 / 66 |
| Read/graph-3x16 | 230,047.0 | 1,033,489.0 | 207,951.5 | 212,459.5 | 6/6 | 20432 / 72 |
| Build/filter | n/a | 1,169.5 | 581.9 | 574.9 | 6/6 | 44 / 6 |
| Build/relationships | n/a | 190.6 | 145.1 | 144.7 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,668.0 | 960.0 | 964.2 | 6/6 | 36 / 18 |
| Build/join | n/a | 2,815.0 | 1,534.5 | 1,451.0 | 6/6 | 59 / 26 |
| Dispatch/lookup | 677.8 | 2,412.5 | 1,173.0 | 1,181.0 | 6/6 | 52 / 17 |
| Dispatch/update | 128.4 | 1,782.5 | 510.4 | 552.2 | 6/6 | 44 / 8 |
| Parallel/lookup | 417.5 | 1,173.5 | 533.6 | 547.2 | 6/6 | 52 / 17 |
| Parallel/read-update | 676.8 | 2,436.0 | 790.5 | 826.0 | 6/6 | 96 / 25 |
