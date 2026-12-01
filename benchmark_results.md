# Dema Benchmark Results

This result is auto generated from a test environment: Comprehensive performance comparison between **Raw SQLite** (via `github.com/mattn/go-sqlite3`) and **Dema ORM**, averaged across **5 consecutive benchmark runs**.

---

## Environment & Methodology

- **OS / Architecture**: Linux `amd64`
- **CPU**: AMD Ryzen 7 PRO 5850U with Radeon Graphics (16 threads)
- **Go Version**: `go1.27.4-X:nodwarf5`
- **SQLite Engine**: Native C SQLite (CGO) via `github.com/mattn/go-sqlite3` (`v1.14.53`)
- **Runs Averaged**: 5 runs per operation (`-count=5 -benchtime=100ms -benchmem`)
- **Metrics Tracked**:
  - **CPU Time**: `ns/op` and delta percentage
  - **Memory Allocated**: `B/op` and delta bytes / percentage
  - **Allocations Count**: `allocs/op` and delta allocations

## 1. In-Memory Database Benchmarks

In-memory benchmarks isolate pure driver and ORM overhead without disk I/O latency.

| Operation | Implementation | Avg Time (ns/op) | CPU Delta | Avg Memory (B/op) | Mem Delta | Avg Allocs/op | Allocs Delta |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **Select By ID (Cached)** | Raw SQLite | 1,251.6 ns | — | 208 B | — | 7.0 | — |
| | **Dema** | **1,552.0 ns** | **+24.0%** | **280 B** | +72 B (+34.6%) | **9.0** | +2 |
| **Select By ID (Transient)** | Raw SQLite | 5,685.4 ns | — | 624 B | — | 24.0 | — |
| | **Dema** | **6,040.4 ns** | **+6.2%** | **696 B** | +72 B (+11.5%) | **26.0** | +2 |
| **Select Filter (Cached)** | Raw SQLite | 18,643.6 ns | — | 1,072 B | — | 61.0 | — |
| | **Dema** | **21,114.2 ns** | **+13.3%** | **1,587 B** | +515 B (+48.1%) | **63.0** | +2 |
| **Select Filter (Transient)** | Raw SQLite | 26,108.0 ns | — | 1,520 B | — | 78.0 | — |
| | **Dema** | **27,521.6 ns** | **+5.4%** | **2,036 B** | +516 B (+34.0%) | **80.0** | +2 |
| **Insert (Cached)** | Raw SQLite | 2,453.2 ns | — | 152 B | — | 3.0 | — |
| | **Dema** | **2,716.8 ns** | **+10.7%** | **208 B** | +56 B (+36.8%) | **5.0** | +2 |
| **Insert (Transient)** | Raw SQLite | 5,272.4 ns | — | 536 B | — | 7.0 | — |
| | **Dema** | **5,673.0 ns** | **+7.6%** | **592 B** | +56 B (+10.4%) | **9.0** | +2 |
| **Update (Cached)** | Raw SQLite | 1,052.2 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **1,392.8 ns** | **+32.4%** | **136 B** | +24 B (+21.4%) | **2.0** | +1 |
| **Update (Transient)** | Raw SQLite | 3,666.6 ns | — | 416 B | — | 5.0 | — |
| | **Dema** | **4,068.4 ns** | **+11.0%** | **440 B** | +24 B (+5.8%) | **6.0** | +1 |
| **Upsert (Cached)** | Raw SQLite | 1,394.8 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **1,655.2 ns** | **+18.7%** | **160 B** | +48 B (+42.9%) | **4.0** | +3 |
| **Upsert (Transient)** | Raw SQLite | 6,650.2 ns | — | 496 B | — | 5.0 | — |
| | **Dema** | **7,408.4 ns** | **+11.4%** | **544 B** | +48 B (+9.7%) | **8.0** | +3 |
| **Count (Cached)** | Raw SQLite | 682.6 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **839.8 ns** | **+23.0%** | **112 B** | 0 B (0.0%) | **1.0** | 0 |
| **Count (Transient)** | Raw SQLite | 2,997.6 ns | — | 304 B | — | 5.0 | — |
| | **Dema** | **3,114.6 ns** | **+3.9%** | **304 B** | 0 B (0.0%) | **5.0** | 0 |
| **Delete (Cached)** | Raw SQLite | 698.0 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **943.1 ns** | **+35.1%** | **144 B** | +32 B (+28.6%) | **3.0** | +2 |
| **Delete (Transient)** | Raw SQLite | 2,468.6 ns | — | 336 B | — | 5.0 | — |
| | **Dema** | **3,518.0 ns** | **+42.5%** | **368 B** | +32 B (+9.5%) | **7.0** | +2 |
| **Insert RETURNING** | Raw SQLite | 4,158.6 ns | — | 200 B | — | 7.0 | — |
| | **Dema** | **4,793.6 ns** | **+15.3%** | **304 B** | +104 B (+52.0%) | **10.0** | +3 |
| **Update RETURNING** | Raw SQLite | 2,937.6 ns | — | 208 B | — | 7.0 | — |
| | **Dema** | **3,654.6 ns** | **+24.4%** | **280 B** | +72 B (+34.6%) | **9.0** | +2 |
| **Delete RETURNING** | Raw SQLite | 1,761.4 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **2,114.4 ns** | **+20.0%** | **160 B** | +48 B (+42.9%) | **4.0** | +3 |
| **Insert Then Select** | Raw SQLite | 165,846.2 ns | — | 327 B | — | 9.0 | — |
| | **Dema** | **154,955.0 ns** | **-6.6%** | **464 B** | +137 B (+42.0%) | **13.0** | +4 |

## 2. Disk Database Benchmarks

Disk benchmarks reflect real-world file-backed storage with WAL journaling.

| Operation | Implementation | Avg Time (ns/op) | CPU Delta | Avg Memory (B/op) | Mem Delta | Avg Allocs/op | Allocs Delta |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **Select By ID (Cached)** | Raw SQLite | 3,683.6 ns | — | 208 B | — | 7.0 | — |
| | **Dema** | **4,137.4 ns** | **+12.3%** | **280 B** | +72 B (+34.6%) | **9.0** | +2 |
| **Select By ID (Transient)** | Raw SQLite | 8,287.0 ns | — | 624 B | — | 24.0 | — |
| | **Dema** | **9,050.8 ns** | **+9.2%** | **696 B** | +72 B (+11.5%) | **26.0** | +2 |
| **Select Filter (Cached)** | Raw SQLite | 22,570.0 ns | — | 1,072 B | — | 61.0 | — |
| | **Dema** | **23,492.0 ns** | **+4.1%** | **1,587 B** | +515 B (+48.1%) | **63.0** | +2 |
| **Select Filter (Transient)** | Raw SQLite | 28,779.6 ns | — | 1,520 B | — | 78.0 | — |
| | **Dema** | **30,977.2 ns** | **+7.6%** | **2,037 B** | +517 B (+34.0%) | **80.0** | +2 |
| **Insert (Cached)** | Raw SQLite | 36,419.4 ns | — | 151 B | — | 3.0 | — |
| | **Dema** | **38,107.8 ns** | **+4.6%** | **208 B** | +57 B (+37.7%) | **5.0** | +2 |
| **Insert (Transient)** | Raw SQLite | 40,334.8 ns | — | 535 B | — | 7.0 | — |
| | **Dema** | **44,392.0 ns** | **+10.1%** | **592 B** | +57 B (+10.7%) | **9.0** | +2 |
| **Update (Cached)** | Raw SQLite | 5,080.4 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **5,541.6 ns** | **+9.1%** | **136 B** | +24 B (+21.4%) | **2.0** | +1 |
| **Update (Transient)** | Raw SQLite | 7,700.0 ns | — | 416 B | — | 5.0 | — |
| | **Dema** | **8,097.6 ns** | **+5.2%** | **440 B** | +24 B (+5.8%) | **6.0** | +1 |
| **Upsert (Cached)** | Raw SQLite | 5,563.4 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **5,874.4 ns** | **+5.6%** | **160 B** | +48 B (+42.9%) | **4.0** | +3 |
| **Upsert (Transient)** | Raw SQLite | 10,448.6 ns | — | 496 B | — | 5.0 | — |
| | **Dema** | **10,889.4 ns** | **+4.2%** | **544 B** | +48 B (+9.7%) | **8.0** | +3 |
| **Count (Cached)** | Raw SQLite | 3,243.4 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **3,288.6 ns** | **+1.4%** | **112 B** | 0 B (0.0%) | **1.0** | 0 |
| **Count (Transient)** | Raw SQLite | 5,463.2 ns | — | 304 B | — | 5.0 | — |
| | **Dema** | **5,673.4 ns** | **+3.8%** | **304 B** | 0 B (0.0%) | **5.0** | 0 |
| **Delete (Cached)** | Raw SQLite | 4,668.0 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **5,036.2 ns** | **+7.9%** | **144 B** | +32 B (+28.6%) | **3.0** | +2 |
| **Delete (Transient)** | Raw SQLite | 6,548.6 ns | — | 336 B | — | 5.0 | — |
| | **Dema** | **6,863.6 ns** | **+4.8%** | **368 B** | +32 B (+9.5%) | **7.0** | +2 |
| **Insert RETURNING** | Raw SQLite | 25,246.4 ns | — | 199 B | — | 7.0 | — |
| | **Dema** | **37,621.4 ns** | **+49.0%** | **304 B** | +105 B (+52.8%) | **10.0** | +3 |
| **Update RETURNING** | Raw SQLite | 7,200.6 ns | — | 208 B | — | 7.0 | — |
| | **Dema** | **7,987.2 ns** | **+10.9%** | **280 B** | +72 B (+34.6%) | **9.0** | +2 |
| **Delete RETURNING** | Raw SQLite | 6,021.2 ns | — | 112 B | — | 1.0 | — |
| | **Dema** | **6,499.4 ns** | **+7.9%** | **160 B** | +48 B (+42.9%) | **4.0** | +3 |
