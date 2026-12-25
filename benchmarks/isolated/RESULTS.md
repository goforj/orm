# Isolated client measurements

- Current 34fccbd7451c5b54d1d991d7c6530c3dfcd691f2
- Base 1d715f38e95b260c84e16dcf33bfc4fa0e77776c
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 34fccbd7451c5b54d1d991d7c6530c3dfcd691f2
- Apple M4 Max
- Field-only consumer (current) median 0.907 s, 23,634,776 archive bytes
- Field-only consumer (base) median 0.919 s, 23,607,790 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 658.6 | 2,099.0 | 937.7 | 964.5 | 6/6 | 36 / 16 |
| Read/rows-10 | 1,921.0 | 5,700.0 | 2,157.0 | 2,270.0 | 6/6 | 90 / 20 |
| Read/rows-100 | 11,410.0 | 47,432.5 | 12,436.5 | 12,365.0 | 6/6 | 634 / 23 |
| Read/rows-1000 | 90,761.5 | 409,710.5 | 94,846.5 | 95,871.5 | 6/6 | 6040 / 27 |
| Read/rows-10000 | 1,155,557.0 | 4,526,097.0 | 1,309,606.0 | 1,370,081.0 | 6/6 | 60084 / 35 |
| Read/graph-2x1 | 3,028.5 | 14,645.0 | 4,025.0 | 4,032.5 | 6/6 | 262 / 41 |
| Read/graph-2x4 | 5,587.0 | 27,059.5 | 6,176.5 | 6,506.5 | 6/6 | 431 / 42 |
| Read/graph-2x16 | 15,481.0 | 68,287.0 | 15,292.0 | 16,016.0 | 6/6 | 1114 / 44 |
| Read/graph-3x1 | 4,701.5 | 26,250.0 | 6,627.0 | 6,637.5 | 6/6 | 462 / 65 |
| Read/graph-3x4 | 25,283.5 | 107,113.0 | 21,558.0 | 22,541.5 | 6/6 | 1850 / 69 |
| Read/graph-3x16 | 230,979.0 | 1,021,828.0 | 207,538.5 | 227,953.0 | 6/6 | 20432.5 / 75 |
| Build/filter | n/a | 1,200.0 | 574.2 | 580.5 | 6/6 | 44 / 7 |
| Build/relationships | n/a | 204.8 | 144.4 | 142.7 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,627.0 | 954.2 | 957.8 | 6/6 | 36 / 19 |
| Build/join | n/a | 2,706.5 | 1,409.0 | 1,421.0 | 6/6 | 59 / 27 |
| Dispatch/lookup | 652.2 | 2,304.5 | 1,137.5 | 1,146.5 | 6/6 | 52 / 19 |
| Dispatch/update | 127.6 | 1,781.5 | 541.3 | 582.0 | 6/6 | 44 / 11 |
| Parallel/lookup | 420.0 | 1,178.5 | 541.7 | 532.3 | 6/6 | 52 / 19 |
| Parallel/read-update | 635.6 | 2,427.0 | 818.4 | 843.0 | 6/6 | 96 / 30 |
