# Benchmark results

Run: 27/12/2026 12:06. Machine: 13th Gen Intel(R) Core(TM) i5-13420H, 12 threads, linux, go1.26.8.

## Load with enough capacity

Time runs from storing the request to storing the final state in the TPM.

| Clients | Bookings | Success | Bookings/s | p50 (ms) | p95 (ms) | p99 (ms) |
|---|---|---|---|---|---|---|
| 1 | 666 | 100.0% | 111 | 5.5 | 9.6 | 11.0 |
| 4 | 1246 | 100.0% | 207 | 13.0 | 26.4 | 34.2 |
| 16 | 1049 | 100.0% | 174 | 70.9 | 131.2 | 167.7 |
| 64 | 943 | 100.0% | 152 | 333.3 | 574.2 | 676.6 |

After every level: nothing overbooked, no temporary holds left, all three servers agree.

## Competition for limited capacity

200 bookings from 50 clients for 30 places: 30 confirmed, 170 cancelled. Nothing overbooked, no holds left.

## Parallel against sequential Hold

Median time for the three Hold requests of one booking.

| Server processing time (ms) | Sequential (ms) | Parallel (ms) | Speedup |
|---|---|---|---|
| 0 | 1.8 | 0.9 | 2.1x |
| 50 | 154.2 | 51.5 | 3.0x |
| 200 | 605.4 | 201.8 | 3.0x |
