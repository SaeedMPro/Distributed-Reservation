// Command scenarios runs every test scenario against real processes. Each one
// gets its own isolated system, so they can run side by side.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/harness"
)

type scenario struct {
	name  string
	want  api.TxState
	units [3]int // flight seats, hotel room nights, conference tickets
	run   func(*harness.System) (api.Transaction, error)
}

func book(s *harness.System, change func(*api.BookingRequest)) (api.Transaction, error) {
	r := harness.Booking()
	if change != nil {
		change(&r)
	}
	id, err := s.Submit(r)
	if err != nil {
		return api.Transaction{}, err
	}
	return s.Await(id, 20*time.Second, 20*time.Millisecond, harness.Final)
}

func first(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

var scenarios = []scenario{
	{"All three servers succeed", api.TxConfirmed, [3]int{1, 2, 1}, func(s *harness.System) (api.Transaction, error) {
		return book(s, nil)
	}},
	{"Flight sold out", api.TxCancelled, [3]int{}, func(s *harness.System) (api.Transaction, error) {
		return book(s, func(r *api.BookingRequest) { r.Flight.Destination = "KIH" })
	}},
	{"Hotel sold out", api.TxCancelled, [3]int{}, func(s *harness.System) (api.Transaction, error) {
		return book(s, func(r *api.BookingRequest) { r.Hotel.City = "TBZ" })
	}},
	{"Conference sold out", api.TxCancelled, [3]int{}, func(s *harness.System) (api.Transaction, error) {
		return book(s, func(r *api.BookingRequest) { r.Conference.ConferenceID = "CONF-FULL" })
	}},
	{"Hotel slower than the deadline", api.TxCancelled, [3]int{}, func(s *harness.System) (api.Transaction, error) {
		if err := s.Fault(api.Hotel, api.Fault{Mode: api.FaultDelay, DelayMS: 5000}); err != nil {
			return api.Transaction{}, err
		}
		t, err := book(s, nil)
		time.Sleep(5500 * time.Millisecond) // the delayed holds arrive after Cancel
		return t, err
	}},
	{"Hold response lost after commit", api.TxConfirmed, [3]int{1, 2, 1}, func(s *harness.System) (api.Transaction, error) {
		if err := s.Fault(api.Flight, api.Fault{Mode: api.FaultDropResponse, Count: 1}); err != nil {
			return api.Transaction{}, err
		}
		t, err := book(s, nil)
		if err == nil && t.Steps[0].Attempts != 2 {
			err = fmt.Errorf("flight took %d attempts, want 2", t.Steps[0].Attempts)
		}
		return t, err
	}},
	{"Hotel killed before Cancel, then restarted", api.TxCancelled, [3]int{}, func(s *harness.System) (t api.Transaction, err error) {
		// The hotel holds a room. The slow conference then refuses, which
		// leaves time to kill the hotel before Cancel is sent.
		if err := s.Fault(api.Conference, api.Fault{Mode: api.FaultDelay, DelayMS: 1000}); err != nil {
			return t, err
		}
		r := harness.Booking()
		r.Conference.ConferenceID = "CONF-FULL"
		id, err := s.Submit(r)
		if err != nil {
			return t, err
		}
		if _, err := s.Await(id, 5*time.Second, 10*time.Millisecond, func(t api.Transaction) bool { return t.Steps[1].Status == api.StepHeld }); err != nil {
			return t, err
		}
		s.Kill("hotel")
		if _, err := s.Await(id, 5*time.Second, 10*time.Millisecond, func(t api.Transaction) bool { return t.State == api.TxCancelling }); err != nil {
			return t, err
		}
		time.Sleep(time.Second)
		if t, err = s.Get(id); err != nil || t.State != api.TxCancelling {
			return t, fmt.Errorf("expected a pending cancel while the hotel is down, got %s (%v)", t.State, err)
		}
		if err := s.StartProcess("hotel"); err != nil {
			return t, err
		}
		return s.Await(id, 10*time.Second, 20*time.Millisecond, harness.Final)
	}},
	{"TPM killed during Hold, then restarted", api.TxCancelled, [3]int{}, func(s *harness.System) (t api.Transaction, err error) {
		return crash(s, api.TxHolding, api.Fault{Mode: api.FaultDelay, DelayMS: 1000})
	}},
	{"TPM killed during Confirm, then restarted", api.TxConfirmed, [3]int{1, 2, 1}, func(s *harness.System) (t api.Transaction, err error) {
		return crash(s, api.TxConfirming, api.Fault{Mode: api.FaultFail, Op: "confirm"})
	}},
}

// crash kills the TPM while the hotel keeps the saga in state at.
func crash(s *harness.System, at api.TxState, f api.Fault) (t api.Transaction, err error) {
	if err := s.Fault(api.Hotel, f); err != nil {
		return t, err
	}
	id, err := s.Submit(harness.Booking())
	if err != nil {
		return t, err
	}
	if _, err := s.Await(id, 5*time.Second, 10*time.Millisecond, func(t api.Transaction) bool { return t.State == at }); err != nil {
		return t, err
	}
	time.Sleep(200 * time.Millisecond) // let the other two servers answer
	s.Kill("tpm")
	if err := first(s.Fault(api.Hotel, api.Fault{Mode: api.FaultNormal}), s.StartProcess("tpm")); err != nil {
		return t, err
	}
	t, err = s.Await(id, 10*time.Second, 20*time.Millisecond, harness.Final)
	time.Sleep(time.Second) // a delayed hold from before the crash may still land
	return t, err
}

type outcome struct {
	tx    api.Transaction
	usage string
	err   error
}

func execute(bin string, sc scenario) (o outcome) {
	s, err := harness.Start(bin)
	if err != nil {
		return outcome{err: err}
	}
	defer s.Stop()
	if o.tx, o.err = sc.run(s); o.err != nil {
		return o
	}
	if o.tx.State != sc.want {
		o.err = fmt.Errorf("state is %s, want %s", o.tx.State, sc.want)
		return o
	}
	usage, err := s.Usage()
	if err != nil {
		o.err = err
		return o
	}
	var got [3]int
	for i, sv := range api.Services {
		got[i] = usage[sv].Units
		if usage[sv].Held != 0 {
			o.err = fmt.Errorf("%s still has %d temporary holds", sv, usage[sv].Held)
		}
	}
	o.usage = fmt.Sprintf("%d / %d / %d", got[0], got[1], got[2])
	if got != sc.units {
		o.err = fmt.Errorf("capacity used %v, want %v", got, sc.units)
	}
	return o
}

func main() {
	bin := flag.String("bin", "bin", "directory with the service binaries")
	out := flag.String("out", "", "write the Markdown report here as well")
	workers := flag.Int("parallel", 3, "scenarios to run at the same time")
	flag.Parse()

	results := make([]outcome, len(scenarios))
	harness.Parallel(len(scenarios), *workers, func(i int) { results[i] = execute(*bin, scenarios[i]) })

	var b strings.Builder
	fmt.Fprintf(&b, "# Scenario results\n\nRun: %s. Machine: %s.\n\n", time.Now().Format("02/01/2006 15:04"), harness.Machine())
	b.WriteString("Capacity used is flight seats / hotel room nights / conference tickets, read from the three servers at the end.\n\n")
	b.WriteString("| # | Scenario | Final state | Failed service | Reason | Capacity used | Time (ms) | Result |\n|---|---|---|---|---|---|---|---|\n")
	failed := 0
	for i, sc := range scenarios {
		r := results[i]
		verdict := "PASS"
		if r.err != nil {
			failed++
			verdict = "FAIL: " + r.err.Error()
		}
		dash := func(s string) string {
			if s == "" {
				return "none"
			}
			return s
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s | %.0f | %s |\n", i+1, sc.name, r.tx.State, dash(string(r.tx.FailedService)),
			dash(r.tx.Reason), r.usage, float64(r.tx.UpdatedAt.Sub(r.tx.CreatedAt).Microseconds())/1000, verdict)
	}
	fmt.Fprintf(&b, "\n%d of %d passed.\n", len(scenarios)-failed, len(scenarios))
	if err := harness.Report(*out, b.String()); err != nil || failed > 0 {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
