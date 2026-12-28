# Isolated client measurements

- Current 7d2f1efa8a4a18a746fdadb369b92bcc48f53850
- Base dfe6fc82bc2e3c0e92e35fddb4d4ce9bb812c695
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 7d2f1efa8a4a18a746fdadb369b92bcc48f53850
- Apple M4 Max
- Field-only consumer (current) median 1.095 s, 24,566,256 archive bytes
- Field-only consumer (base) median 1.043 s, 24,183,344 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 749.5 | 2,355.5 | 1,048.5 | 975.0 | 12/12 | 36 / 14 |
| Read/rows-10 | 2,032.5 | 6,342.5 | 2,409.5 | 2,388.5 | 12/12 | 90 / 18 |
| Read/rows-100 | 12,252.0 | 49,124.0 | 13,048.5 | 13,251.5 | 12/12 | 634 / 21 |
| Read/rows-1000 | 95,425.0 | 433,757.0 | 100,277.5 | 99,594.0 | 12/12 | 6040 / 25 |
| Read/rows-10000 | 1,337,058.5 | 4,811,145.5 | 1,465,585.5 | 1,389,464.0 | 12/12 | 60084 / 35 |
| Read/graph-2x1 | 3,440.0 | 17,227.5 | 4,757.0 | 4,588.0 | 12/12 | 262 / 36 |
| Read/graph-2x4 | 6,486.5 | 28,756.0 | 6,959.0 | 6,883.5 | 12/12 | 431 / 37 |
| Read/graph-2x16 | 16,752.0 | 68,422.0 | 17,210.0 | 16,326.0 | 12/12 | 1114 / 39 |
| Read/graph-3x1 | 5,403.0 | 29,169.5 | 7,594.0 | 7,646.0 | 12/12 | 462 / 57 |
| Read/graph-3x4 | 26,777.0 | 114,579.0 | 23,068.0 | 23,994.0 | 12/12 | 1850 / 62 |
| Read/graph-3x16 | 255,854.5 | 1,104,583.5 | 226,928.0 | 222,982.0 | 12/12 | 20432 / 69 |
| Build/filter | n/a | 1,302.0 | 528.5 | 534.2 | 12/12 | 44 / 5 |
| Build/relationships | n/a | 235.1 | 144.4 | 146.9 | 12/12 | 6 / 2 |
| Build/projection | n/a | 1,995.5 | 1,057.5 | 1,114.5 | 11/12 | 36 / 17 |
| Build/join | n/a | 2,888.5 | 1,575.5 | 1,755.5 | 12/12 | 59 / 25 |
| Dispatch/lookup | 783.2 | 2,564.0 | 1,133.5 | 1,251.0 | 12/12 | 52 / 15 |
| Dispatch/update | 133.4 | 2,046.5 | 564.8 | 609.1 | 12/12 | 44 / 8 |
| Parallel/lookup | 553.4 | 1,621.0 | 803.0 | 690.8 | 11/12 | 52 / 14 |
| Parallel/read-update | 827.7 | 3,278.0 | 1,267.5 | 1,415.0 | 12/12 | 96 / 22 |
