# Isolated client measurements

- Current d38e63cc9e4fdee6f4bbeaf645bbbb5268801e20
- Base e3b04f399c644a1cce4b247740729c0c3a86d670
- go version go1.27.5 darwin/arm64
- 12 samples, 200ms per client case, one consumer compile per sample, GOMAXPROCS=4
- gorm.io/gorm v1.31.2
- Harness d38e63cc9e4fdee6f4bbeaf645bbbb5268801e20
- Apple M4 Max
- Field-only consumer (current) median 1.077 s, 24,140,024 archive bytes
- Field-only consumer (base) median 0.975 s, 24,022,572 archive bytes

Medians include client work and result checks on a fixed in-memory driver. They exclude server execution, network latency and persistence. Wins count paired samples with lower native time than GORM. Shared hosts can skew elapsed times. See the benchmark guide for methodology.

| Workload | SQL ns | GORM ns | Native ns | Base native ns | Wins | GORM / native allocs |
|---|---:|---:|---:|---:|---:|---:|
| Read/rows-1 | 664.9 | 2,203.0 | 945.0 | 994.5 | 12/12 | 36 / 14 |
| Read/rows-10 | 1,939.5 | 6,120.0 | 2,313.0 | 2,271.5 | 12/12 | 90 / 18 |
| Read/rows-100 | 11,722.5 | 48,148.0 | 12,703.5 | 12,817.5 | 12/12 | 634 / 21 |
| Read/rows-1000 | 93,545.0 | 419,054.5 | 98,175.5 | 99,746.5 | 12/12 | 6040 / 25 |
| Read/rows-10000 | 1,339,329.0 | 4,560,472.0 | 1,326,487.0 | 1,367,538.0 | 12/12 | 60082.5 / 35 |
| Read/graph-2x1 | 3,193.0 | 15,418.0 | 4,355.0 | 4,256.5 | 12/12 | 262 / 36 |
| Read/graph-2x4 | 5,946.5 | 27,197.0 | 6,413.0 | 6,310.5 | 12/12 | 431 / 37 |
| Read/graph-2x16 | 16,264.0 | 69,226.0 | 15,924.0 | 16,155.5 | 12/12 | 1114 / 39 |
| Read/graph-3x1 | 4,987.0 | 27,478.0 | 7,001.5 | 7,323.0 | 12/12 | 462 / 57 |
| Read/graph-3x4 | 26,156.0 | 111,585.5 | 22,636.5 | 22,847.0 | 12/12 | 1850 / 62 |
| Read/graph-3x16 | 238,987.0 | 1,054,495.0 | 211,341.0 | 210,578.5 | 12/12 | 20432 / 69 |
| Build/filter | n/a | 1,241.5 | 536.5 | 534.2 | 12/12 | 44 / 5 |
| Build/relationships | n/a | 194.8 | 148.8 | 149.1 | 12/12 | 6 / 2 |
| Build/projection | n/a | 1,702.0 | 947.9 | 954.0 | 12/12 | 36 / 17 |
| Build/join | n/a | 2,753.0 | 1,444.5 | 1,481.5 | 12/12 | 59 / 25 |
| Dispatch/lookup | 659.2 | 2,415.0 | 1,097.5 | 1,138.0 | 12/12 | 52 / 15 |
| Dispatch/update | 129.0 | 1,801.0 | 616.8 | 628.6 | 12/12 | 44 / 8 |
| Parallel/lookup | 437.4 | 1,236.5 | 580.9 | 611.9 | 12/12 | 52 / 14 |
| Parallel/read-update | 635.0 | 2,516.5 | 1,098.5 | 1,277.0 | 12/12 | 96 / 22 |
