# Isolated client measurements

- Current 4f1f8045d7f44034fc5550d9d67eb0760697b28f
- Base 7d2f1efa8a4a18a746fdadb369b92bcc48f53850
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 4f1f8045d7f44034fc5550d9d67eb0760697b28f
- Apple M4 Max
- Field-only consumer (current) median 1.106 s, 24,632,268 archive bytes
- Field-only consumer (base) median 1.069 s, 24,565,974 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 734.5 | 2,301.5 | 1,040.0 | 978.3 | 12/12 | 36 / 14 |
| Read/rows-10 | 2,060.0 | 5,973.5 | 2,308.5 | 2,339.5 | 12/12 | 90 / 18 |
| Read/rows-100 | 12,881.5 | 50,912.5 | 14,075.0 | 12,870.0 | 12/12 | 634 / 21 |
| Read/rows-1000 | 95,317.5 | 431,789.5 | 105,932.0 | 99,790.5 | 12/12 | 6040 / 25 |
| Read/rows-10000 | 1,384,014.0 | 4,843,643.0 | 1,384,536.0 | 1,440,948.0 | 12/12 | 60084 / 35 |
| Read/graph-2x1 | 3,551.5 | 17,030.0 | 4,576.5 | 4,319.0 | 12/12 | 262 / 36 |
| Read/graph-2x4 | 6,437.5 | 28,331.5 | 6,946.0 | 6,554.5 | 12/12 | 431 / 37 |
| Read/graph-2x16 | 17,150.5 | 68,219.0 | 16,782.0 | 15,925.5 | 12/12 | 1114 / 39 |
| Read/graph-3x1 | 5,548.5 | 29,244.0 | 7,534.5 | 7,154.5 | 12/12 | 462 / 57 |
| Read/graph-3x4 | 27,389.0 | 114,322.5 | 22,931.5 | 22,778.5 | 12/12 | 1850 / 62 |
| Read/graph-3x16 | 237,267.5 | 1,075,598.0 | 219,227.0 | 215,541.0 | 12/12 | 20432 / 69 |
| Build/filter | n/a | 1,246.5 | 516.2 | 511.1 | 12/12 | 44 / 5 |
| Build/relationships | n/a | 212.9 | 145.5 | 144.7 | 11/12 | 6 / 2 |
| Build/projection | n/a | 1,852.0 | 1,033.0 | 1,016.0 | 12/12 | 36 / 17 |
| Build/join | n/a | 2,931.5 | 1,526.5 | 1,501.0 | 12/12 | 59 / 25 |
| Dispatch/lookup | 722.2 | 2,496.5 | 1,129.0 | 1,205.5 | 12/12 | 52 / 15 |
| Dispatch/update | 131.8 | 1,887.0 | 559.4 | 568.5 | 12/12 | 44 / 8 |
| Parallel/lookup | 511.8 | 1,410.0 | 644.3 | 684.2 | 12/12 | 52 / 14 |
| Parallel/read-update | 828.4 | 3,158.0 | 1,303.5 | 1,130.0 | 12/12 | 96 / 22 |
