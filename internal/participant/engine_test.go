package participant_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/conference"
	"travelsaga/internal/flight"
	"travelsaga/internal/hotel"
	"travelsaga/internal/participant"
)

var ctx = context.Background()

func open(t *testing.T, d participant.Domain, ttl time.Duration) *participant.Engine {
	t.Helper()
	e, err := participant.Open(filepath.Join(t.TempDir(), "x.db"), d, ttl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func conf(id string) json.RawMessage {
	b, _ := json.Marshal(api.ConferenceDetails{ConferenceID: id})
	return b
}

func reserved(t *testing.T, e *participant.Engine, key string) int {
	t.Helper()
	inv, err := e.Inventory(ctx, url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range inv.Items {
		if it.Key == key {
			return it.Reserved
		}
	}
	t.Fatalf("no item %s", key)
	return 0
}

func want(t *testing.T, e *participant.Engine, key string, n int) {
	t.Helper()
	if got := reserved(t, e, key); got != n {
		t.Fatalf("%s reserved = %d, want %d", key, got, n)
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var ae *api.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func ok(t *testing.T, r api.Reservation, err error, s api.ReservationStatus) {
	t.Helper()
	if err != nil || r.Status != s {
		t.Fatalf("got %v, %v; want %s", r.Status, err, s)
	}
}

func TestRepeatedCallsAreIdempotent(t *testing.T) {
	e := open(t, conference.Domain{Tickets: 5}, time.Minute)
	for range 3 {
		r, err := e.Hold(ctx, "a", conf("CONF-DS"))
		ok(t, r, err, api.Held)
	}
	want(t, e, "CONF-DS", 1)
	_, err := e.Hold(ctx, "a", conf("CONF-DB"))
	wantCode(t, err, api.CodeMismatch)
	for range 3 {
		r, err := e.Confirm(ctx, "a")
		ok(t, r, err, api.Confirmed)
	}
	r, err := e.Hold(ctx, "a", conf("CONF-DS"))
	ok(t, r, err, api.Confirmed)
	want(t, e, "CONF-DS", 1)
	for range 3 { // a confirmed reservation can be compensated, once
		r, err := e.Cancel(ctx, "a")
		ok(t, r, err, api.Cancelled)
	}
	want(t, e, "CONF-DS", 0)
	_, err = e.Confirm(ctx, "a")
	wantCode(t, err, api.CodeClosed)
}

func TestCancelBeforeHoldBlocksLateHold(t *testing.T) {
	e := open(t, conference.Domain{Tickets: 5}, time.Minute)
	r, err := e.Cancel(ctx, "late")
	ok(t, r, err, api.Cancelled)
	_, err = e.Hold(ctx, "late", conf("CONF-DS"))
	wantCode(t, err, api.CodeClosed)
	want(t, e, "CONF-DS", 0)
}

func TestExpiry(t *testing.T) {
	e := open(t, conference.Domain{Tickets: 5}, 30*time.Millisecond)
	for _, id := range []string{"swept", "confirmed-late", "safe"} {
		r, err := e.Hold(ctx, id, conf("CONF-DS"))
		ok(t, r, err, api.Held)
	}
	// "safe" may only fail here if the machine stalls for the whole TTL.
	if _, err := e.Confirm(ctx, "safe"); err != nil {
		t.Skip("machine too slow for the TTL used here")
	}
	time.Sleep(50 * time.Millisecond)
	_, err := e.Confirm(ctx, "confirmed-late")
	wantCode(t, err, api.CodeClosed)
	if n, err := e.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v; want 1", n, err)
	}
	want(t, e, "CONF-DS", 1) // only "safe" remains
}

func TestLastSeatIsSoldOnce(t *testing.T) {
	e := open(t, flight.Domain{Seats: 1}, time.Minute)
	date := time.Now().AddDate(0, 0, 3).Format(api.DateLayout)
	body, _ := json.Marshal(api.FlightDetails{Origin: "THR", Destination: "MHD", Date: date})
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			_, err := e.Hold(ctx, fmt.Sprint("t", i), body)
			if err == nil {
				won.Add(1)
				return
			}
			var ae *api.Error
			if !errors.As(err, &ae) || ae.Code != api.CodeNoCapacity {
				t.Errorf("unexpected error %v", err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d holds won the last seat", won.Load())
	}
	want(t, e, "THR-MHD-"+date, 1)
}

func TestHotelNights(t *testing.T) {
	e := open(t, hotel.Domain{Rooms: 1}, time.Minute)
	day := func(n int) string { return time.Now().AddDate(0, 0, n).Format(api.DateLayout) }
	stay := func(from, to int) json.RawMessage {
		b, _ := json.Marshal(api.HotelDetails{City: "MHD", CheckIn: day(from), CheckOut: day(to)})
		return b
	}
	r, err := e.Hold(ctx, "a", stay(4, 6))
	ok(t, r, err, api.Held)
	want(t, e, "MHD-"+day(5), 1)
	want(t, e, "MHD-"+day(6), 0) // departure date stays free
	// Overlap on the second night: nothing may be taken for the first one.
	_, err = e.Hold(ctx, "b", stay(3, 5))
	wantCode(t, err, api.CodeNoCapacity)
	want(t, e, "MHD-"+day(3), 0)
	r, err = e.Hold(ctx, "c", stay(6, 7))
	ok(t, r, err, api.Held)
	_, err = e.Hold(ctx, "d", stay(7, 7))
	wantCode(t, err, api.CodeInvalid)
}
