# Isolated client measurements

- Current 5a6f36ffe55e18aedf224a8ce32993ddc060d411
- Base 4578ca27142ee0af51b8b58d104bd53e774c8b3a
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 5a6f36ffe55e18aedf224a8ce32993ddc060d411
- Apple M4 Max
- Field-only consumer (current) median 0.950 s, 23,852,302 archive bytes
- Field-only consumer (base) median 0.931 s, 23,614,594 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 665.7 | 2,166.0 | 948.0 | 935.7 | 6/6 | 36 / 15 |
| Read/rows-10 | 1,891.0 | 5,770.5 | 2,156.5 | 2,171.0 | 6/6 | 90 / 19 |
| Read/rows-100 | 11,318.5 | 47,912.5 | 12,640.5 | 13,359.5 | 6/6 | 634 / 22 |
| Read/rows-1000 | 90,397.0 | 411,317.5 | 96,016.0 | 96,639.0 | 6/6 | 6040 / 26 |
| Read/rows-10000 | 1,157,425.0 | 4,530,744.5 | 1,355,182.5 | 1,437,723.0 | 6/6 | 60083 / 34 |
| Read/graph-2x1 | 3,006.0 | 14,785.0 | 4,283.5 | 4,387.5 | 6/6 | 262 / 40 |
| Read/graph-2x4 | 5,611.5 | 26,612.5 | 6,400.5 | 6,479.5 | 6/6 | 431 / 41 |
| Read/graph-2x16 | 15,408.5 | 66,714.0 | 15,815.5 | 16,332.0 | 6/6 | 1114 / 43 |
| Read/graph-3x1 | 4,716.0 | 26,036.0 | 6,867.0 | 7,248.0 | 6/6 | 462 / 64 |
| Read/graph-3x4 | 25,459.0 | 107,057.0 | 21,893.0 | 22,497.0 | 6/6 | 1850 / 68 |
| Read/graph-3x16 | 229,302.5 | 1,015,905.0 | 205,471.0 | 212,448.0 | 6/6 | 20432 / 74 |
| Build/filter | n/a | 1,167.0 | 586.3 | 580.3 | 6/6 | 44 / 6 |
| Build/relationships | n/a | 200.1 | 148.9 | 142.5 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,664.5 | 945.9 | 939.0 | 6/6 | 36 / 18 |
| Build/join | n/a | 2,679.0 | 1,465.5 | 1,449.5 | 6/6 | 59 / 26 |
| Dispatch/lookup | 651.9 | 2,442.5 | 1,114.0 | 1,205.0 | 6/6 | 52 / 16 |
| Dispatch/update | 128.0 | 1,819.0 | 538.8 | 527.2 | 6/6 | 44 / 8 |
| Parallel/lookup | 416.0 | 1,231.0 | 583.0 | 636.1 | 6/6 | 52 / 15 |
| Parallel/read-update | 628.3 | 2,446.0 | 939.8 | 900.6 | 6/6 | 96 / 23 |
