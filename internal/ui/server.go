// Package ui is the web interface. Pages are rendered in Go with templ, and
// HTMX attributes refresh the live parts. There is no handwritten JavaScript.
package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a-h/templ"

	"travelsaga/internal/api"
	"travelsaga/internal/catalog"
	"travelsaga/internal/tpm"
)

//go:embed static
var static embed.FS

type Server struct {
	TPM     string
	Servers map[api.Service]*tpm.Client // demo page only; nil hides the page
	HTTP    *http.Client

	mu          sync.Mutex
	conferences []api.InventoryItem // last known, for the dropdown
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", cache(http.FileServerFS(static)))
	mux.HandleFunc("GET /{$}", s.form)
	mux.HandleFunc("POST /book", s.book)
	mux.HandleFunc("GET /tx/{id}", s.transaction)
	mux.HandleFunc("GET /tx/{id}/live", s.live)
	mux.HandleFunc("GET /history", s.history)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	if s.demoOn() {
		mux.HandleFunc("GET /demo", s.demo)
		mux.HandleFunc("POST /demo/fault", s.setFault)
	}
	return http.NewCrossOriginProtection().Handler(mux)
}

func (s *Server) demoOn() bool { return s.Servers != nil }

func cache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "max-age=3600")
		h.ServeHTTP(w, r)
	})
}

// call sends one request to the TPM.
func (s *Server) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.TPM+path, body)
	if err != nil {
		return err
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		e := &api.Error{Status: resp.StatusCode}
		if err := json.NewDecoder(resp.Body).Decode(e); err != nil {
			return errors.New(resp.Status)
		}
		return e
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	var b bytes.Buffer
	if err := c.Render(r.Context(), &b); err != nil {
		slog.Error("render", "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = b.WriteTo(w)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, msg := http.StatusBadGateway, "ناظر تراکنش در دسترس نیست. کمی بعد دوباره تلاش کنید."
	var e *api.Error
	if errors.As(err, &e) {
		status = e.Status
		if msg = reason(e.Code); e.Code == api.CodeNotFound {
			msg = "تراکنشی با این شناسه پیدا نشد."
		}
	}
	slog.Warn("request failed", "path", r.URL.Path, "err", err)
	render(w, r, status, errorPage(s.demoOn(), msg))
}

// conferenceList returns the current list, or the last known one when the
// conference server is down. With no list at all the form shows a text box.
func (s *Server) conferenceList(ctx context.Context) []api.InventoryItem {
	var inv map[api.Service]api.Inventory
	// The date filter keeps the flight and hotel parts of the answer small.
	err := s.call(ctx, http.MethodGet, "/v1/inventory?date="+today(0), nil, &inv)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && len(inv[api.Conference].Items) > 0 {
		s.conferences = inv[api.Conference].Items
	}
	return s.conferences
}

func today(plus int) string { return time.Now().In(tehran).AddDate(0, 0, plus).Format(api.DateLayout) }

type formData struct {
	Req         api.BookingRequest
	Conferences []api.InventoryItem
	Errors      []string
	Min, Max    string
}

// knownConference reports whether the chosen id is in the list. A blank or
// unknown id gets an option of its own, so the form never changes it silently.
func (d formData) knownConference() bool {
	return slices.ContainsFunc(d.Conferences, func(c api.InventoryItem) bool { return c.Key == d.Req.Conference.ConferenceID })
}

func (s *Server) formData(ctx context.Context, req api.BookingRequest, errs ...string) formData {
	return formData{Req: req, Errors: errs, Conferences: s.conferenceList(ctx),
		Min: today(0), Max: today(catalog.DaysAhead - 1)}
}

func (s *Server) form(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query() // demo links prefill the form
	get := func(k, def string) string {
		if v := q.Get(k); v != "" {
			return v
		}
		return def
	}
	req := api.BookingRequest{
		RequestKey: rand.Text(),
		Flight:     api.FlightDetails{Origin: get("origin", "THR"), Destination: get("destination", "MHD"), Date: get("date", today(7))},
		Hotel:      api.HotelDetails{City: get("city", "MHD"), CheckIn: get("check_in", today(7)), CheckOut: get("check_out", today(9))},
		Conference: api.ConferenceDetails{ConferenceID: get("conference", "CONF-DS")},
	}
	w.Header().Set("Cache-Control", "no-store") // a reused key would return the old transaction
	render(w, r, http.StatusOK, formPage(s.demoOn(), s.formData(r.Context(), req)))
}

func (s *Server) book(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	req := api.BookingRequest{
		RequestKey: v("request_key"),
		Flight:     api.FlightDetails{Origin: v("origin"), Destination: v("destination"), Date: v("date")},
		Hotel:      api.HotelDetails{City: v("city"), CheckIn: v("check_in"), CheckOut: v("check_out")},
		Conference: api.ConferenceDetails{ConferenceID: v("conference")},
	}
	if errs := check(req); len(errs) > 0 {
		req.RequestKey = rand.Text()
		render(w, r, http.StatusUnprocessableEntity, formPage(s.demoOn(), s.formData(r.Context(), req, errs...)))
		return
	}
	var out struct{ ID string }
	if err := s.call(r.Context(), http.MethodPost, "/v1/transactions", req, &out); err != nil {
		var e *api.Error
		if errors.As(err, &e) {
			req.RequestKey = rand.Text()
			render(w, r, e.Status, formPage(s.demoOn(), s.formData(r.Context(), req, reason(e.Code))))
			return
		}
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/tx/"+url.PathEscape(out.ID), http.StatusSeeOther)
}

// check returns every problem at once, in Persian. The TPM validates again.
func check(b api.BookingRequest) (errs []string) {
	add := func(bad bool, msg string) {
		if bad {
			errs = append(errs, msg)
		}
	}
	add(b.Flight.Origin == b.Flight.Destination, "مبدأ و مقصد پرواز باید متفاوت باشند.")
	_, err := time.Parse(api.DateLayout, b.Flight.Date)
	add(err != nil, "تاریخ پرواز را وارد کنید.")
	add(err == nil && b.Flight.Date < today(0), "تاریخ پرواز نمی‌تواند در گذشته باشد.")
	_, err1 := time.Parse(api.DateLayout, b.Hotel.CheckIn)
	_, err2 := time.Parse(api.DateLayout, b.Hotel.CheckOut)
	add(err1 != nil || err2 != nil, "تاریخ ورود و خروج هتل را وارد کنید.")
	if err1 == nil && err2 == nil {
		add(b.Hotel.CheckIn < today(0), "تاریخ ورود به هتل نمی‌تواند در گذشته باشد.")
		_, err := b.Hotel.Nights()
		add(b.Hotel.CheckOut <= b.Hotel.CheckIn, "تاریخ خروج باید بعد از تاریخ ورود باشد.")
		add(err != nil && b.Hotel.CheckOut > b.Hotel.CheckIn, "مدت اقامت حداکثر "+fa(api.MaxNights)+" شب است.")
	}
	add(b.Conference.Validate() != nil, "شناسه کنفرانس را وارد کنید.")
	return errs
}

func (s *Server) load(r *http.Request) (t api.Transaction, err error) {
	err = s.call(r.Context(), http.MethodGet, "/v1/transactions/"+url.PathEscape(r.PathValue("id")), nil, &t)
	return t, err
}

func (s *Server) transaction(w http.ResponseWriter, r *http.Request) {
	t, err := s.load(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	render(w, r, http.StatusOK, txPage(s.demoOn(), t))
}

// live returns only the part that HTMX replaces. On an error HTMX keeps the
// old content and tries again a second later.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	t, err := s.load(r)
	if err != nil {
		http.Error(w, "unavailable", http.StatusBadGateway)
		return
	}
	render(w, r, http.StatusOK, txLive(t))
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	var list []api.Transaction
	if err := s.call(r.Context(), http.MethodGet, "/v1/transactions", nil, &list); err != nil {
		s.fail(w, r, err)
		return
	}
	render(w, r, http.StatusOK, historyPage(s.demoOn(), list))
}

type serverView struct {
	Service api.Service
	Online  bool
	Inv     api.Inventory
}

func (s *Server) demo(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	if _, err := time.Parse(api.DateLayout, date); err != nil {
		date = today(7)
	}
	views := make([]serverView, len(api.Services))
	var wg sync.WaitGroup
	for i, sv := range api.Services {
		wg.Go(func() {
			inv, err := s.Servers[sv].Inventory(r.Context(), url.Values{"date": {date}})
			views[i] = serverView{Service: sv, Online: err == nil, Inv: inv}
		})
	}
	wg.Wait()
	render(w, r, http.StatusOK, demoPage(date, views))
}

func (s *Server) setFault(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	c, ok := s.Servers[api.Service(r.PostFormValue("service"))]
	if !ok {
		s.fail(w, r, api.Errorf(http.StatusBadRequest, api.CodeInvalid, "unknown service"))
		return
	}
	delay, _ := strconv.Atoi(r.PostFormValue("delay_ms"))
	count, _ := strconv.Atoi(r.PostFormValue("count"))
	err := c.SetFault(r.Context(), api.Fault{Mode: api.FaultMode(r.PostFormValue("mode")), Op: r.PostFormValue("op"), DelayMS: delay, Count: count})
	if err != nil {
		var e *api.Error
		if !errors.As(err, &e) {
			err = api.Errorf(http.StatusBadGateway, api.CodeUnreachable, "%v", err)
		}
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/demo", http.StatusSeeOther)
}
