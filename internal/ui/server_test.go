package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"travelsaga/internal/api"
)

func fakeTPM(t *testing.T, state api.TxState) *Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/inventory", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) })
	mux.HandleFunc("POST /v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		var b api.BookingRequest
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil || b.RequestKey != "key" {
			t.Errorf("bad request %+v, %v", b, err)
		}
		api.WriteJSON(w, http.StatusAccepted, map[string]string{"id": "TX-1"})
	})
	mux.HandleFunc("GET /v1/transactions/{id}", func(w http.ResponseWriter, r *http.Request) {
		api.WriteJSON(w, http.StatusOK, api.Transaction{ID: "TX-1", State: state,
			FailedService: api.Hotel, Reason: "<script>", Steps: []api.Step{{Service: api.Hotel, Status: api.StepHeld}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Server{TPM: srv.URL, HTTP: srv.Client()}
}

func do(s *Server, method, path string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func valid() url.Values {
	return url.Values{"request_key": {"key"}, "origin": {"THR"}, "destination": {"MHD"}, "date": {today(3)},
		"city": {"MHD"}, "check_in": {today(3)}, "check_out": {today(4)}, "conference": {"CONF-DS"}}
}

func TestBookRedirects(t *testing.T) {
	w := do(fakeTPM(t, api.TxHolding), "POST", "/book", valid())
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/tx/TX-1" {
		t.Fatalf("%d %s", w.Code, w.Header().Get("Location"))
	}
}

func TestBookValidation(t *testing.T) {
	for field, bad := range map[string]string{"destination": "THR", "date": today(-2), "check_out": today(3), "check_in": "x", "conference": " "} {
		f := valid()
		f.Set(field, bad)
		w := do(fakeTPM(t, api.TxHolding), "POST", "/book", f)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `role="alert"`) {
			t.Errorf("%s=%q: got %d", field, bad, w.Code)
		}
	}
}

func TestPollingStopsAtFinalState(t *testing.T) {
	for state, polls := range map[api.TxState]bool{api.TxHolding: true, api.TxCancelling: true, api.TxConfirmed: false, api.TxCancelled: false} {
		body := do(fakeTPM(t, state), "GET", "/tx/TX-1/live", nil).Body.String()
		if strings.Contains(body, "hx-trigger") != polls {
			t.Errorf("%s: polling should be %v", state, polls)
		}
		if strings.Contains(body, "<script>") {
			t.Error("reason was not escaped")
		}
	}
}

func TestDemoIsHiddenByDefault(t *testing.T) {
	if w := do(fakeTPM(t, api.TxHolding), "GET", "/demo", nil); w.Code != http.StatusNotFound {
		t.Fatalf("got %d", w.Code)
	}
}

func TestConferenceField(t *testing.T) {
	s := fakeTPM(t, api.TxHolding)
	if body := do(s, "GET", "/", nil).Body.String(); !strings.Contains(body, `<input id="conference"`) {
		t.Error("no text box although the list is unavailable")
	}
	s.conferences = []api.InventoryItem{{Key: "CONF-DS"}, {Key: "CONF-NET"}}
	for _, id := range []string{"CONF-NET", "OTHER"} {
		body := do(s, "GET", "/?conference="+id, nil).Body.String()
		if !strings.Contains(body, `<select id="conference"`) || !strings.Contains(body, `<option value="`+id+`" selected>`) {
			t.Errorf("%s is not selected in the dropdown", id)
		}
	}
}
