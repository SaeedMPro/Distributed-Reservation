// Command bench measures response time and success rate on real processes.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/harness"
)

func main() {
	bin := flag.String("bin", "bin", "directory with the service binaries")
	out := flag.String("out", "", "write the Markdown report here as well")
	perLevel := flag.Duration("duration", 6*time.Second, "time per concurrency level")
	flag.Parse()

	var b strings.Builder
	fmt.Fprintf(&b, "# Benchmark results\n\nRun: %s. Machine: %s.\n", time.Now().Format("02/01/2006 15:04"), harness.Machine())
	err := load(&b, *bin, *perLevel)
	if err == nil {
		err = contention(&b, *bin)
	}
	if err == nil {
		err = parallelism(&b, *bin)
	}
	if e := harness.Report(*out, b.String()); err == nil {
		err = e
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

func quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[min(int(q*float64(len(sorted))), len(sorted)-1)]
}

// check verifies the invariants after a run with n confirmed bookings.
func check(s *harness.System, n int) error {
	u, err := s.Usage()
	if err != nil {
		return err
	}
	for _, sv := range api.Services {
		units := n
		if sv == api.Hotel {
			units = 2 * n // two nights per booking
		}
		if x := u[sv]; x.Overbooked || x.Held != 0 || x.Confirmed != n || x.Units != units {
			return fmt.Errorf("%s is inconsistent: %+v, want %d confirmed", sv, x, n)
		}
	}
	return nil
}

// load drives the TPM with a fixed number of clients that each send the next
// booking as soon as the previous one is final.
func load(b *strings.Builder, bin string, d time.Duration) error {
	b.WriteString("\n## Load with enough capacity\n\nTime runs from storing the request to storing the final state in the TPM.\n\n")
	b.WriteString("| Clients | Bookings | Success | Bookings/s | p50 (ms) | p95 (ms) | p99 (ms) |\n|---|---|---|---|---|---|---|\n")
	for _, clients := range []int{1, 4, 16, 64} {
		s, err := harness.Start(bin, "SEED_CAPACITY=1000000")
		if err != nil {
			return err
		}
		var mu sync.Mutex
		var ms []float64
		var confirmed, total int
		var firstErr error
		began := time.Now()
		harness.Parallel(clients, clients, func(int) {
			for time.Since(began) < d {
				id, err := s.Submit(harness.Booking())
				var t api.Transaction
				if err == nil {
					t, err = s.Await(id, 30*time.Second, 5*time.Millisecond, harness.Final)
				}
				mu.Lock()
				if err != nil {
					firstErr = err
					mu.Unlock()
					return
				}
				total++
				if t.State == api.TxConfirmed {
					confirmed++
				}
				ms = append(ms, float64(t.UpdatedAt.Sub(t.CreatedAt).Microseconds())/1000)
				mu.Unlock()
			}
		})
		took := time.Since(began).Seconds()
		if firstErr == nil {
			firstErr = check(s, confirmed)
		}
		s.Stop()
		if firstErr != nil {
			return firstErr
		}
		slices.Sort(ms)
		fmt.Fprintf(b, "| %d | %d | %.1f%% | %.0f | %.1f | %.1f | %.1f |\n", clients, total, 100*float64(confirmed)/float64(total),
			float64(total)/took, quantile(ms, .5), quantile(ms, .95), quantile(ms, .99))
	}
	b.WriteString("\nAfter every level: nothing overbooked, no temporary holds left, all three servers agree.\n")
	return nil
}

// contention sends more bookings than there are seats.
func contention(b *strings.Builder, bin string) error {
	const seats, requests = 30, 200
	s, err := harness.Start(bin, fmt.Sprintf("SEED_CAPACITY=%d", seats))
	if err != nil {
		return err
	}
	defer s.Stop()
	var confirmed, cancelled atomic.Int32
	var failure atomic.Value
	harness.Parallel(requests, 50, func(int) {
		id, err := s.Submit(harness.Booking())
		var t api.Transaction
		if err == nil {
			t, err = s.Await(id, 30*time.Second, 10*time.Millisecond, harness.Final)
		}
		switch {
		case err != nil:
			failure.Store(err)
		case t.State == api.TxConfirmed:
			confirmed.Add(1)
		default:
			cancelled.Add(1)
		}
	})
	if err, ok := failure.Load().(error); ok {
		return err
	}
	if err := check(s, int(confirmed.Load())); err != nil {
		return err
	}
	fmt.Fprintf(b, "\n## Competition for limited capacity\n\n%d bookings from 50 clients for %d places: %d confirmed, %d cancelled. Nothing overbooked, no holds left.\n",
		requests, seats, confirmed.Load(), cancelled.Load())
	return nil
}

// parallelism compares three parallel Holds with three Holds in a row. Every
// server gets the same artificial delay to stand in for real processing time.
func parallelism(b *strings.Builder, bin string) error {
	b.WriteString("\n## Parallel against sequential Hold\n\nMedian time for the three Hold requests of one booking.\n\n")
	b.WriteString("| Server processing time (ms) | Sequential (ms) | Parallel (ms) | Speedup |\n|---|---|---|---|\n")
	s, err := harness.Start(bin, "SEED_CAPACITY=1000000")
	if err != nil {
		return err
	}
	defer s.Stop()
	ctx, req, n := context.Background(), harness.Booking(), 0
	const rounds = 15
	for _, delay := range []int{0, 50, 200} {
		for _, sv := range api.Services {
			f := api.Fault{Mode: api.FaultDelay, DelayMS: delay}
			if delay == 0 {
				f = api.Fault{Mode: api.FaultNormal}
			}
			if err := s.Fault(sv, f); err != nil {
				return err
			}
		}
		var seq, par []float64
		for range rounds {
			// Alternate the two so that background noise affects both.
			for _, parallel := range []bool{false, true} {
				n++
				id := fmt.Sprint("bench-", n)
				errs := make([]error, len(api.Services))
				began := time.Now()
				workers := 1
				if parallel {
					workers = len(api.Services)
				}
				harness.Parallel(len(api.Services), workers, func(i int) {
					sv := api.Services[i]
					errs[i] = s.Clients[sv].Hold(ctx, id, req.Details(sv))
				})
				ms := float64(time.Since(began).Microseconds()) / 1000
				for i, sv := range api.Services {
					if errs[i] != nil {
						return errs[i]
					}
					if err := s.Clients[sv].Cancel(ctx, id); err != nil {
						return err
					}
				}
				if parallel {
					par = append(par, ms)
				} else {
					seq = append(seq, ms)
				}
			}
		}
		slices.Sort(seq)
		slices.Sort(par)
		a, c := quantile(seq, .5), quantile(par, .5)
		fmt.Fprintf(b, "| %d | %.1f | %.1f | %.1fx |\n", delay, a, c, a/c)
	}
	return nil
}
