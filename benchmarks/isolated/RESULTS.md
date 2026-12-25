# Isolated client measurements

- Current 7dbe8f81b874c62c602c8d467442b519fa72d009
- Base 34fccbd7451c5b54d1d991d7c6530c3dfcd691f2
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 7dbe8f81b874c62c602c8d467442b519fa72d009
- Apple M4 Max
- Field-only consumer (current) median 0.937 s, 23,698,378 archive bytes
- Field-only consumer (base) median 0.932 s, 23,634,506 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 672.3 | 2,136.5 | 944.9 | 940.1 | 6/6 | 36 / 16 |
| Read/rows-10 | 1,914.0 | 5,921.0 | 2,310.5 | 2,274.5 | 6/6 | 90 / 20 |
| Read/rows-100 | 11,577.5 | 48,429.5 | 12,787.0 | 12,599.0 | 6/6 | 634 / 23 |
| Read/rows-1000 | 92,101.0 | 419,476.5 | 98,574.5 | 96,601.5 | 6/6 | 6040 / 27 |
| Read/rows-10000 | 1,179,744.0 | 4,612,326.0 | 1,330,556.0 | 1,347,904.5 | 6/6 | 60081.5 / 35 |
| Read/graph-2x1 | 3,126.5 | 15,557.0 | 4,317.5 | 4,208.0 | 6/6 | 262 / 41 |
| Read/graph-2x4 | 5,852.5 | 27,421.5 | 6,150.5 | 6,577.5 | 6/6 | 431 / 42 |
| Read/graph-2x16 | 15,826.0 | 68,545.5 | 15,548.0 | 15,440.0 | 6/6 | 1114 / 44 |
| Read/graph-3x1 | 4,992.5 | 27,763.5 | 6,999.5 | 7,126.5 | 6/6 | 462 / 65 |
| Read/graph-3x4 | 25,494.5 | 108,200.0 | 22,786.5 | 22,013.5 | 6/6 | 1850 / 69 |
| Read/graph-3x16 | 231,274.5 | 1,034,550.5 | 213,638.5 | 217,167.5 | 6/6 | 20432.5 / 75 |
| Build/filter | n/a | 1,215.0 | 579.1 | 578.2 | 6/6 | 44 / 7 |
| Build/relationships | n/a | 203.5 | 143.6 | 144.4 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,665.0 | 967.0 | 967.8 | 6/6 | 36 / 19 |
| Build/join | n/a | 2,921.0 | 1,490.0 | 1,564.0 | 6/6 | 59 / 27 |
| Dispatch/lookup | 663.3 | 2,374.5 | 1,133.0 | 1,170.5 | 6/6 | 52 / 19 |
| Dispatch/update | 128.2 | 1,783.0 | 544.4 | 553.0 | 6/6 | 44 / 11 |
| Parallel/lookup | 414.8 | 1,257.5 | 568.9 | 621.8 | 6/6 | 52 / 19 |
| Parallel/read-update | 635.4 | 2,467.5 | 821.1 | 926.0 | 6/6 | 96 / 30 |
