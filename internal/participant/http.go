package participant

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/service"
)

// faults holds the simulated behaviour of this server.
type faults struct {
	mu  sync.Mutex
	cur api.Fault
}

func (f *faults) get() api.Fault {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cur.Mode == "" {
		return api.Fault{Mode: api.FaultNormal}
	}
	return f.cur
}

func (f *faults) set(v api.Fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur = v
}

// take returns the fault for one request and uses up one of its count.
func (f *faults) take(op string) api.Fault {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur := f.cur
	if cur.Mode == "" || cur.Mode == api.FaultNormal || cur.Op != op {
		return api.Fault{Mode: api.FaultNormal}
	}
	if cur.Count > 0 {
		if f.cur.Count--; f.cur.Count == 0 {
			f.cur = api.Fault{}
		}
	}
	return cur
}

// Handler exposes the engine over REST. allowFaults enables /admin/fault.
func (e *Engine) Handler(allowFaults bool) http.Handler {
	f := &faults{}
	mux := http.NewServeMux()

	handle := func(pattern, op string, status int, fn func(context.Context, *http.Request, []byte) (api.Reservation, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			var body json.RawMessage
			if op == "hold" {
				if err := api.ReadJSON(w, r, &body); err != nil {
					api.WriteError(w, err)
					return
				}
			}
			id := r.PathValue("txID")
			fault := f.take(op)
			switch fault.Mode {
			case api.FaultDelay:
				// Deliberately ignores client disconnects, like a server that
				// works through a backlog after its caller has given up.
				time.Sleep(time.Duration(fault.DelayMS) * time.Millisecond)
			case api.FaultFail:
				st := http.StatusConflict
				if op != "hold" {
					st = http.StatusServiceUnavailable // retriable
				}
				api.WriteError(w, api.Errorf(st, api.CodeInjected, "simulated %s failure", op))
				return
			}
			// Once accepted, an operation finishes even if the caller leaves.
			res, err := fn(context.WithoutCancel(r.Context()), r, body)
			slog.Info(op, "tx", id, "status", res.Status, "err", err)
			if fault.Mode == api.FaultDropResponse {
				panic(http.ErrAbortHandler) // committed, but the caller never hears it
			}
			if err != nil {
				api.WriteError(w, err)
				return
			}
			api.WriteJSON(w, status, res)
		})
	}
	handle("PUT /v1/reservations/{txID}", "hold", http.StatusOK,
		func(ctx context.Context, r *http.Request, b []byte) (api.Reservation, error) {
			return e.Hold(ctx, r.PathValue("txID"), b)
		})
	handle("POST /v1/reservations/{txID}/confirm", "confirm", http.StatusOK,
		func(ctx context.Context, r *http.Request, _ []byte) (api.Reservation, error) {
			return e.Confirm(ctx, r.PathValue("txID"))
		})
	handle("POST /v1/reservations/{txID}/cancel", "cancel", http.StatusOK,
		func(ctx context.Context, r *http.Request, _ []byte) (api.Reservation, error) {
			return e.Cancel(ctx, r.PathValue("txID"))
		})

	mux.HandleFunc("GET /v1/reservations/{txID}", func(w http.ResponseWriter, r *http.Request) {
		res, err := e.Get(r.Context(), r.PathValue("txID"))
		if err != nil {
			api.WriteError(w, err)
			return
		}
		api.WriteJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("GET /v1/inventory", func(w http.ResponseWriter, r *http.Request) {
		inv, err := e.Inventory(r.Context(), r.URL.Query())
		if err != nil {
			api.WriteError(w, err)
			return
		}
		inv.Fault = f.get()
		api.WriteJSON(w, http.StatusOK, inv)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := e.db.PingContext(r.Context()); err != nil {
			api.WriteError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if allowFaults {
		mux.HandleFunc("PUT /admin/fault", func(w http.ResponseWriter, r *http.Request) {
			var v api.Fault
			if err := api.ReadJSON(w, r, &v); err != nil {
				api.WriteError(w, err)
				return
			}
			if v.Op == "" {
				v.Op = "hold"
			}
			okMode := v.Mode == api.FaultNormal || v.Mode == api.FaultFail || v.Mode == api.FaultDelay || v.Mode == api.FaultDropResponse
			okOp := v.Op == "hold" || v.Op == "confirm" || v.Op == "cancel"
			if !okMode || !okOp || v.Count < 0 || v.DelayMS < 0 || v.DelayMS > 60_000 {
				api.WriteError(w, api.Errorf(http.StatusBadRequest, api.CodeInvalid, "unsupported fault"))
				return
			}
			f.set(v)
			slog.Warn("fault changed", "mode", v.Mode, "op", v.Op, "delay_ms", v.DelayMS, "count", v.Count)
			api.WriteJSON(w, http.StatusOK, f.get())
		})
	}
	return mux
}

// Main runs one reservation server as a standalone process.
func Main(d Domain, defaultAddr string) {
	name := string(d.Service())
	addr := service.Init(name, defaultAddr)
	e, err := Open(service.Env("DB_PATH", "data/"+name+".db"), d, service.EnvDuration("HOLD_TTL", time.Minute))
	if err != nil {
		service.Fatal("open database", err)
	}
	defer e.Close()
	every := service.EnvDuration("SWEEP_INTERVAL", 5*time.Second)
	service.Run(addr, e.Handler(service.EnvBool("DEMO_MODE")), func(ctx context.Context) { e.RunSweeper(ctx, every) })
}
