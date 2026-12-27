# Performance report

Measured with `make bench` on local processes, without Docker.

- Date: 27/12/2026
- Computer: Intel Core i5-13420H with 12 threads, Linux, Go 1.26.8
- Raw output: [bench.md](results/bench.md)

All processes ran on one computer, so these numbers do not include real network delay.

## Enough capacity for everyone

Each simulated client sends its next booking as soon as the previous one is finished. Time is measured from saving the request to saving the final state in the TPM.

| Clients | Bookings | Success | Bookings per second | Median (ms) | 95th percentile (ms) | 99th percentile (ms) |
|---|---|---|---|---|---|---|
| 1 | 666 | 100% | 111 | 5.5 | 9.6 | 11.0 |
| 4 | 1246 | 100% | 207 | 13.0 | 26.4 | 34.2 |
| 16 | 1049 | 100% | 174 | 70.9 | 131.2 | 167.7 |
| 64 | 943 | 100% | 152 | 333.3 | 574.2 | 676.6 |

Throughput was highest with 4 clients. With more clients, requests mostly wait longer. The likely cause is the TPM database: every transaction is written safely to disk several times, and SQLite allows one writer at a time. This is the price of decisions that survive a crash.

## More requests than places

50 clients sent 200 bookings for 30 places. Exactly 30 were confirmed and 170 were cancelled. That is a 15% success rate, the highest possible here. Nothing was overbooked and no temporary holds were left.

## Parallel and sequential Hold

All three servers were given the same artificial processing time. The numbers are medians of 15 runs.

| Server processing time (ms) | One after another (ms) | In parallel (ms) | Speedup |
|---|---|---|---|
| 0 | 1.8 | 0.9 | 2.1x |
| 50 | 154.2 | 51.5 | 3.0x |
| 200 | 605.4 | 201.8 | 3.0x |

In parallel, the total time is close to that of the slowest server, not the sum of all three. When the servers have almost nothing to do, communication overhead matters more and the speedup is smaller.
