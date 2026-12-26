# Isolated client measurements

- Current 4578ca27142ee0af51b8b58d104bd53e774c8b3a
- Base d95012d4912ffd83382c7afa023ba12a55ea9266
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 4578ca27142ee0af51b8b58d104bd53e774c8b3a
- Apple M4 Max
- Field-only consumer (current) median 0.938 s, 23,614,870 archive bytes
- Field-only consumer (base) median 0.935 s, 23,729,834 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 657.3 | 2,115.5 | 932.9 | 938.9 | 6/6 | 36 / 15 |
| Read/rows-10 | 1,896.0 | 5,737.0 | 2,170.5 | 2,222.0 | 6/6 | 90 / 19 |
| Read/rows-100 | 11,191.0 | 47,146.0 | 12,564.5 | 12,547.0 | 6/6 | 634 / 22 |
| Read/rows-1000 | 89,981.0 | 410,399.0 | 94,773.0 | 96,147.0 | 6/6 | 6040 / 26 |
| Read/rows-10000 | 1,181,057.0 | 4,567,336.0 | 1,353,275.5 | 1,390,961.5 | 6/6 | 60083 / 34 |
| Read/graph-2x1 | 2,988.5 | 14,697.0 | 4,171.0 | 4,153.5 | 6/6 | 262 / 40 |
| Read/graph-2x4 | 5,599.5 | 26,403.5 | 6,271.5 | 6,345.5 | 6/6 | 431 / 41 |
| Read/graph-2x16 | 15,630.0 | 68,419.0 | 15,464.5 | 15,518.0 | 6/6 | 1114 / 43 |
| Read/graph-3x1 | 4,750.5 | 26,699.0 | 7,278.0 | 6,768.0 | 6/6 | 462 / 64 |
| Read/graph-3x4 | 25,660.0 | 108,518.5 | 22,296.5 | 22,125.0 | 6/6 | 1850 / 68 |
| Read/graph-3x16 | 230,046.0 | 1,018,554.5 | 208,710.0 | 212,073.5 | 6/6 | 20432 / 74 |
| Build/filter | n/a | 1,186.5 | 583.2 | 583.5 | 6/6 | 44 / 6 |
| Build/relationships | n/a | 189.9 | 142.6 | 143.4 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,632.0 | 935.7 | 944.7 | 6/6 | 36 / 18 |
| Build/join | n/a | 2,718.0 | 1,416.5 | 1,476.0 | 6/6 | 59 / 26 |
| Dispatch/lookup | 664.2 | 2,365.5 | 1,231.0 | 1,124.5 | 6/6 | 52 / 18 |
| Dispatch/update | 128.4 | 1,839.0 | 545.2 | 509.6 | 6/6 | 44 / 8 |
| Parallel/lookup | 436.9 | 1,196.5 | 639.6 | 567.9 | 6/6 | 52 / 17 |
| Parallel/read-update | 637.5 | 2,537.5 | 1,029.2 | 815.6 | 6/6 | 96 / 25 |
