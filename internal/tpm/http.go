package tpm

import (
	"log/slog"
	"net/http"
	"sync"

	"travelsaga/internal/api"
)

const listLimit = 100

func (o *Orchestrator) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		var req api.BookingRequest
		if err := api.ReadJSON(w, r, &req); err != nil {
			api.WriteError(w, err)
			return
		}
		id, err := o.Submit(r.Context(), req)
		if err != nil {
			api.WriteError(w, err)
			return
		}
		w.Header().Set("Location", "/v1/transactions/"+id)
		api.WriteJSON(w, http.StatusAccepted, map[string]string{"id": id})
	})
	mux.HandleFunc("GET /v1/transactions", func(w http.ResponseWriter, r *http.Request) {
		list, err := o.store.List(r.Context(), listLimit, false)
		if err != nil {
			api.WriteError(w, err)
			return
		}
		api.WriteJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("GET /v1/transactions/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := o.store.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			api.WriteError(w, err)
			return
		}
		api.WriteJSON(w, http.StatusOK, t)
	})
	// Servers that do not answer are simply missing from the result.
	mux.HandleFunc("GET /v1/inventory", func(w http.ResponseWriter, r *http.Request) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		out := map[api.Service]api.Inventory{}
		for s, c := range o.clients {
			wg.Go(func() {
				inv, err := c.Inventory(r.Context(), r.URL.Query())
				if err != nil {
					slog.Warn("inventory unavailable", "server", s, "err", err)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				out[s] = inv
			})
		}
		wg.Wait()
		api.WriteJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := o.store.db.PingContext(r.Context()); err != nil {
			api.WriteError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
