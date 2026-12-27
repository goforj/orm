# Isolated client measurements

- Current 9548db2fe87a7a2cab61fc81c0097d3dd298f0fb
- Base 5a6f36ffe55e18aedf224a8ce32993ddc060d411
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness 9548db2fe87a7a2cab61fc81c0097d3dd298f0fb
- Apple M4 Max
- Field-only consumer (current) median 0.966 s, 23,852,366 archive bytes
- Field-only consumer (base) median 0.962 s, 23,852,020 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 655.5 | 2,141.5 | 963.7 | 989.6 | 6/6 | 36 / 15 |
| Read/rows-10 | 1,937.0 | 6,075.5 | 2,263.0 | 2,361.5 | 6/6 | 90 / 19 |
| Read/rows-100 | 12,016.0 | 49,145.5 | 13,225.5 | 13,049.5 | 6/6 | 634 / 22 |
| Read/rows-1000 | 92,756.0 | 424,872.0 | 98,142.5 | 100,250.0 | 6/6 | 6040 / 26 |
| Read/rows-10000 | 1,208,450.5 | 4,651,923.0 | 1,348,266.0 | 1,356,742.5 | 6/6 | 60082 / 34 |
| Read/graph-2x1 | 3,202.5 | 15,504.0 | 4,439.0 | 4,729.0 | 6/6 | 262 / 38 |
| Read/graph-2x4 | 6,024.5 | 27,725.5 | 6,615.0 | 6,732.0 | 6/6 | 431 / 39 |
| Read/graph-2x16 | 17,016.0 | 70,153.5 | 15,915.5 | 16,798.0 | 6/6 | 1114 / 41 |
| Read/graph-3x1 | 4,885.0 | 28,727.5 | 7,361.5 | 7,509.5 | 6/6 | 462 / 60 |
| Read/graph-3x4 | 26,166.5 | 111,371.0 | 22,073.0 | 23,326.5 | 6/6 | 1850 / 65 |
| Read/graph-3x16 | 238,626.5 | 1,101,639.5 | 223,783.0 | 217,594.0 | 6/6 | 20432.5 / 71 |
| Build/filter | n/a | 1,250.5 | 593.7 | 602.8 | 6/6 | 44 / 6 |
| Build/relationships | n/a | 216.3 | 151.3 | 150.1 | 6/6 | 6 / 2 |
| Build/projection | n/a | 1,806.5 | 1,046.0 | 969.6 | 6/6 | 36 / 18 |
| Build/join | n/a | 2,848.0 | 1,590.0 | 1,535.0 | 6/6 | 59 / 26 |
| Dispatch/lookup | 759.4 | 2,526.0 | 1,214.5 | 1,213.5 | 6/6 | 52 / 16 |
| Dispatch/update | 130.6 | 1,938.5 | 550.3 | 550.2 | 6/6 | 44 / 8 |
| Parallel/lookup | 474.6 | 1,352.0 | 665.1 | 663.1 | 6/6 | 52 / 15 |
| Parallel/read-update | 711.2 | 2,735.5 | 997.9 | 986.2 | 6/6 | 96 / 23 |
