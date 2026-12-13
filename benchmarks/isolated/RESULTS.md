# Isolated client measurements

- Current 94efbfb7d103a8b92b7e853c803dbe5de178a92f
- Base d0805abc46ce1ac3b45ce7cb13c3e4098af04ae9
- go version go1.27.5 darwin/arm64
- 6 samples, 200ms each, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Apple M4 Max

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 656.0 | 2,146.0 | 912.0 | 919.2 | 6/6 | 36 / 17 |
| Read/rows-10 | 1,890.0 | 5,624.0 | 2,153.5 | 2,120.0 | 6/6 | 90 / 21 |
| Read/rows-100 | 11,508.0 | 47,116.5 | 12,090.0 | 12,065.5 | 6/6 | 634 / 24 |
| Read/rows-1000 | 89,791.5 | 407,144.5 | 92,241.0 | 91,665.5 | 6/6 | 6040 / 28 |
| Read/rows-10000 | 1,158,309.0 | 4,489,495.0 | 1,247,742.5 | 1,303,428.0 | 6/6 | 60084 / 36 |
| Read/graph-2x1 | 3,058.5 | 15,091.5 | 4,032.5 | 3,988.0 | 6/6 | 262 / 43 |
| Read/graph-2x4 | 5,689.0 | 26,856.5 | 6,085.5 | 6,220.5 | 6/6 | 431 / 44 |
| Read/graph-2x16 | 16,173.5 | 67,492.0 | 15,771.0 | 15,546.0 | 6/6 | 1114 / 46 |
| Read/graph-3x1 | 4,740.5 | 25,553.0 | 6,229.0 | 6,619.5 | 6/6 | 462 / 69 |
| Read/graph-3x4 | 25,912.5 | 107,422.0 | 21,971.0 | 22,824.0 | 6/6 | 1850 / 73 |
| Read/graph-3x16 | 228,214.0 | 1,016,938.0 | 216,787.5 | 218,158.0 | 6/6 | 20432 / 79 |
| Build/filter | n/a | 1,165.0 | 517.6 | 516.5 | 6/6 | 44 / 8 |
| Build/relationships | n/a | 186.4 | 135.8 | 419.9 | 6/6 | 6 / 3 |
| Build/projection | n/a | 1,652.0 | 975.8 | 970.4 | 6/6 | 36 / 20 |
| Build/join | n/a | 2,700.0 | 1,345.0 | 1,346.5 | 6/6 | 59 / 27 |
| Dispatch/lookup | 641.4 | 2,327.5 | 1,065.0 | 1,054.0 | 6/6 | 52 / 20 |
| Dispatch/update | 127.0 | 1,750.5 | 515.2 | 514.9 | 6/6 | 44 / 14 |
| Parallel/lookup | 409.1 | 1,159.0 | 524.8 | 518.4 | 6/6 | 52 / 20 |
| Parallel/read-update | 623.5 | 2,357.5 | 802.5 | 796.5 | 6/6 | 96 / 34 |
