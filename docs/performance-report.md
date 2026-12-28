# Performance report

## Main findings

- **Every booking succeeds when there is capacity**, even with 64 clients at once.
- **Nothing is overbooked** when there are more requests than places.
- **Parallel Hold is about three times faster** than asking the servers one after another.
- **The likely bottleneck is the TPM database**, so more clients mean longer waits, not more bookings per second.

## How it is measured

`make bench` starts its own copy of the system with temporary databases, runs the three experiments below and prints the results. It also checks that nothing is overbooked and that no temporary holds are left.

The figures are rounded results from a laptop with an Intel Core i5-13420H and 12 threads, running Linux without Docker. They will differ on other computers. Even on the same one, response times under load can vary by more than half between runs, depending on what else is running. Look at the pattern rather than the exact values. All processes share one computer, so real network delay is not included.

## 1. Enough capacity for everyone

Each simulated client sends its next booking as soon as the previous one is finished. Response time runs from saving the request to saving the final state in the TPM.

| Clients | Success | Bookings per second | Median (ms) | 95th percentile (ms) | 99th percentile (ms) |
|---|---|---|---|---|---|
| 1 | 100% | 110 | 6 | 10 | 11 |
| 4 | 100% | 210 | 13 | 26 | 34 |
| 16 | 100% | 170 | 70 | 130 | 170 |
| 64 | 100% | 150 | 330 | 570 | 680 |

Throughput is highest with 4 clients. Beyond that, requests mostly wait in line. Every transaction is written safely to disk several times, and SQLite allows one writer at a time. This is the price of decisions that survive a crash.

## 2. More requests than places

50 clients send 200 bookings for 30 places.

| Bookings | Confirmed | Cancelled | Overbooked | Holds left |
|---|---|---|---|---|
| 200 | 30 | 170 | 0 | 0 |

A 15% success rate is the highest possible here, because only 30 places exist.

## 3. Parallel and sequential Hold

All three servers are given the same artificial processing time. Each figure is the median of 15 rounds.

| Server processing time (ms) | One after another (ms) | In parallel (ms) | Speedup |
|---|---|---|---|
| 0 | 1.8 | 0.9 | 2x |
| 50 | 154 | 52 | 3x |
| 200 | 605 | 202 | 3x |

In parallel, the total time is close to that of the slowest server, not the sum of all three. When the servers have almost nothing to do, communication overhead matters more and the speedup is smaller.
