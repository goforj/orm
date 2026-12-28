# Isolated client measurements

- Current dfe6fc82bc2e3c0e92e35fddb4d4ce9bb812c695
- Base d38e63cc9e4fdee6f4bbeaf645bbbb5268801e20
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness dfe6fc82bc2e3c0e92e35fddb4d4ce9bb812c695
- Apple M4 Max
- Field-only consumer (current) median 0.959 s, 24,183,626 archive bytes
- Field-only consumer (base) median 0.953 s, 24,139,742 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 660.6 | 2,134.0 | 925.2 | 942.0 | 12/12 | 36 / 14 |
| Read/rows-10 | 1,928.5 | 5,852.0 | 2,219.5 | 2,241.5 | 12/12 | 90 / 18 |
| Read/rows-100 | 11,499.0 | 48,133.5 | 12,718.5 | 12,662.5 | 12/12 | 634 / 21 |
| Read/rows-1000 | 91,426.0 | 415,219.0 | 97,567.0 | 97,176.0 | 12/12 | 6040 / 25 |
| Read/rows-10000 | 1,234,027.5 | 4,545,318.0 | 1,312,993.5 | 1,397,227.5 | 12/12 | 60083.5 / 35 |
| Read/graph-2x1 | 3,051.0 | 14,956.0 | 4,104.0 | 4,158.0 | 12/12 | 262 / 36 |
| Read/graph-2x4 | 5,681.0 | 26,643.5 | 6,239.0 | 6,284.5 | 12/12 | 431 / 37 |
| Read/graph-2x16 | 16,015.5 | 67,733.5 | 15,797.0 | 15,605.5 | 12/12 | 1114 / 39 |
| Read/graph-3x1 | 4,724.0 | 26,271.5 | 6,765.5 | 6,772.5 | 12/12 | 462 / 57 |
| Read/graph-3x4 | 25,646.0 | 108,335.0 | 21,857.0 | 22,004.5 | 12/12 | 1850 / 62 |
| Read/graph-3x16 | 229,977.5 | 1,027,843.0 | 207,483.0 | 207,854.5 | 12/12 | 20432 / 69 |
| Build/filter | n/a | 1,173.0 | 512.0 | 527.4 | 12/12 | 44 / 5 |
| Build/relationships | n/a | 188.8 | 141.3 | 147.2 | 12/12 | 6 / 2 |
| Build/projection | n/a | 1,648.0 | 931.7 | 948.1 | 12/12 | 36 / 17 |
| Build/join | n/a | 2,692.0 | 1,429.0 | 1,434.5 | 12/12 | 59 / 25 |
| Dispatch/lookup | 652.2 | 2,343.0 | 1,061.0 | 1,067.0 | 12/12 | 52 / 15 |
| Dispatch/update | 127.8 | 1,765.5 | 592.4 | 607.7 | 12/12 | 44 / 8 |
| Parallel/lookup | 416.5 | 1,197.0 | 554.0 | 553.4 | 12/12 | 52 / 14 |
| Parallel/read-update | 630.8 | 2,437.5 | 998.0 | 1,033.5 | 12/12 | 96 / 22 |
