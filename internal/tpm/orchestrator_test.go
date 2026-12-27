package tpm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/conference"
	"travelsaga/internal/flight"
	"travelsaga/internal/hotel"
	"travelsaga/internal/participant"
	"travelsaga/internal/tpm"
)

type world struct {
	t       *testing.T
	o       *tpm.Orchestrator
	store   *tpm.Store
	clients map[api.Service]*tpm.Client
	servers map[api.Service]*httptest.Server
}

var cfg = tpm.Config{HoldDeadline: 900 * time.Millisecond, RetryMin: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond}

func setup(t *testing.T, ttl time.Duration) *world {
	w := &world{t: t, clients: map[api.Service]*tpm.Client{}, servers: map[api.Service]*httptest.Server{}}
	for _, d := range []participant.Domain{flight.Domain{Seats: 3}, hotel.Domain{Rooms: 3}, conference.Domain{Tickets: 3}} {
		e, err := participant.Open(filepath.Join(t.TempDir(), "p.db"), d, ttl)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { e.Close() })
		s := httptest.NewServer(e.Handler(true))
		t.Cleanup(s.Close)
		w.servers[d.Service()] = s
		w.clients[d.Service()] = tpm.NewClient(d.Service(), s.URL, 300*time.Millisecond)
	}
	st, err := tpm.OpenStore(filepath.Join(t.TempDir(), "tpm.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.store, w.o = st, tpm.New(ctx, st, w.clients, cfg)
	t.Cleanup(func() { cancel(); w.o.Wait(); st.Close() })
	return w
}

func request() api.BookingRequest {
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(api.DateLayout) }
	return api.BookingRequest{
		Flight:     api.FlightDetails{Origin: "THR", Destination: "MHD", Date: day(5)},
		Hotel:      api.HotelDetails{City: "MHD", CheckIn: day(5), CheckOut: day(7)},
		Conference: api.ConferenceDetails{ConferenceID: "CONF-DS"},
	}
}

func (w *world) fault(s api.Service, f api.Fault) {
	w.t.Helper()
	if err := w.clients[s].SetFault(context.Background(), f); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) submit(r api.BookingRequest) string {
	w.t.Helper()
	id, err := w.o.Submit(context.Background(), r)
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) await(id string, state api.TxState) api.Transaction {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		t, err := w.store.Get(context.Background(), id)
		if err != nil {
			w.t.Fatal(err)
		}
		if t.State == state {
			return t
		}
		if t.State.Final() || time.Now().After(end) {
			w.t.Fatalf("state %s (%s), want %s; steps %+v", t.State, t.Reason, state, t.Steps)
		}
	}
}

// units checks how much capacity each server has given out in total.
func (w *world) units(flight, hotel, conf int) {
	w.t.Helper()
	for s, want := range map[api.Service]int{api.Flight: flight, api.Hotel: hotel, api.Conference: conf} {
		inv, err := w.clients[s].Inventory(context.Background(), url.Values{})
		if err != nil {
			w.t.Fatal(err)
		}
		got := 0
		for _, it := range inv.Items {
			got += it.Reserved
		}
		if got != want {
			w.t.Errorf("%s: %d units reserved, want %d", s, got, want)
		}
	}
}

func TestSuccessUsesThreeThreads(t *testing.T) {
	t.Parallel()
	w := setup(t, time.Minute)
	r := request()
	r.RequestKey = "k"
	id := w.submit(r)
	if again := w.submit(r); again != id {
		t.Fatalf("double submit created %s and %s", id, again)
	}
	tx := w.await(id, api.TxConfirmed)
	w.units(1, 2, 1)
	threads := map[int]bool{}
	for _, s := range tx.Steps {
		threads[s.ThreadID] = true
	}
	if len(threads) != 3 {
		t.Errorf("holds ran on threads %v, want 3 different ones", threads)
	}
}

func TestSoldOutCompensates(t *testing.T) {
	t.Parallel()
	for _, s := range api.Services {
		t.Run(string(s), func(t *testing.T) {
			t.Parallel()
			w := setup(t, time.Minute)
			r := request()
			switch s {
			case api.Flight:
				r.Flight.Destination = "KIH"
			case api.Hotel:
				r.Hotel.City = "TBZ"
			case api.Conference:
				r.Conference.ConferenceID = "CONF-FULL"
			}
			tx := w.await(w.submit(r), api.TxCancelled)
			if tx.FailedService != s || tx.Reason != api.CodeNoCapacity {
				t.Errorf("blamed %s/%s", tx.FailedService, tx.Reason)
			}
			w.units(0, 0, 0)
		})
	}
}

func TestLateHoldAfterTimeout(t *testing.T) {
	t.Parallel()
	w := setup(t, time.Minute)
	w.fault(api.Hotel, api.Fault{Mode: api.FaultDelay, DelayMS: 1500})
	tx := w.await(w.submit(request()), api.TxCancelled)
	if tx.Reason != api.CodeTimeout {
		t.Errorf("reason %s", tx.Reason)
	}
	time.Sleep(1700 * time.Millisecond) // let the delayed holds land
	w.units(0, 0, 0)
}

func TestLostResponseIsRetriedWithoutDuplicate(t *testing.T) {
	t.Parallel()
	w := setup(t, time.Minute)
	for _, op := range []string{"hold", "confirm"} {
		w.fault(api.Flight, api.Fault{Mode: api.FaultDropResponse, Op: op, Count: 1})
		w.await(w.submit(request()), api.TxConfirmed)
	}
	w.units(2, 4, 2)
}

func TestUnreachableServerNeedsNoCompensation(t *testing.T) {
	t.Parallel()
	w := setup(t, time.Minute)
	w.servers[api.Conference].Close()
	tx := w.await(w.submit(request()), api.TxCancelled)
	if tx.Steps[2].Status != api.StepUnreachable {
		t.Errorf("conference step is %s", tx.Steps[2].Status)
	}
}

func TestExpiredHoldAtConfirmCompensatesAll(t *testing.T) {
	t.Parallel()
	w := setup(t, 400*time.Millisecond)
	// The conference refuses to answer Confirm until its hold is over, while
	// the other two are already confirmed.
	w.fault(api.Conference, api.Fault{Mode: api.FaultFail, Op: "confirm"})
	id := w.submit(request())
	time.Sleep(600 * time.Millisecond)
	w.fault(api.Conference, api.Fault{Mode: api.FaultNormal})
	tx := w.await(id, api.TxCancelled)
	if tx.FailedService != api.Conference || tx.Reason != api.CodeClosed {
		t.Errorf("blamed %s/%s", tx.FailedService, tx.Reason)
	}
	w.units(0, 0, 0)
}

func TestRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op        string // the TPM stops while this operation cannot finish
		at, final api.TxState
	}{
		{"hold", api.TxHolding, api.TxCancelled},
		{"confirm", api.TxConfirming, api.TxConfirmed},
		{"cancel", api.TxCancelling, api.TxCancelled},
	} {
		t.Run(tc.op, func(t *testing.T) {
			t.Parallel()
			w := setup(t, time.Minute)
			ctx, crash := context.WithCancel(context.Background())
			first := tpm.New(ctx, w.store, w.clients, cfg)
			r := request()
			if tc.op == "hold" {
				w.fault(api.Hotel, api.Fault{Mode: api.FaultDelay, DelayMS: 250})
			} else {
				w.fault(api.Hotel, api.Fault{Mode: api.FaultFail, Op: tc.op})
			}
			if tc.op == "cancel" {
				r.Conference.ConferenceID = "CONF-FULL"
			}
			id, err := first.Submit(context.Background(), r)
			if err != nil {
				t.Fatal(err)
			}
			w.await(id, tc.at)
			crash()
			first.Wait()
			w.fault(api.Hotel, api.Fault{Mode: api.FaultNormal})
			if err := w.o.Recover(context.Background()); err != nil {
				t.Fatal(err)
			}
			w.await(id, tc.final)
			time.Sleep(300 * time.Millisecond) // delayed hold, if any
			if tc.final == api.TxConfirmed {
				w.units(1, 2, 1)
			} else {
				w.units(0, 0, 0)
			}
		})
	}
}

func TestInvalidRequestIsRefused(t *testing.T) {
	t.Parallel()
	w := setup(t, time.Minute)
	r := request()
	r.Hotel.CheckOut = r.Hotel.CheckIn
	_, err := w.o.Submit(context.Background(), r)
	if e, ok := err.(*api.Error); !ok || e.Status != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
}
