// Package tpm is the Transaction Processing Monitor. It runs every booking as
// an orchestrated saga:
//
//	Hold x3 in parallel   compensatable steps, undone by Cancel
//	save CONFIRMING       pivot: from here the saga only moves forward
//	Confirm x3            retriable steps, repeated until they succeed
//
// Every decision is stored in the saga log before it is acted on, so a crashed
// TPM can finish its work after a restart.
package tpm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"travelsaga/internal/api"
)

// Event types in the saga log.
const (
	EvState        = "STATE"
	EvRecovered    = "RECOVERED"
	EvHoldStart    = "HOLD_START"
	EvHoldRetry    = "HOLD_RETRY"
	EvHeld         = "HOLD_OK"
	EvRejected     = "HOLD_REJECTED"
	EvUnknown      = "HOLD_UNKNOWN"
	EvUnreachable  = "HOLD_UNREACHABLE"
	EvConfirmStart = "CONFIRM_START"
	EvConfirmRetry = "CONFIRM_RETRY"
	EvConfirmed    = "CONFIRM_OK"
	EvRefused      = "CONFIRM_REFUSED"
	EvCancelStart  = "CANCEL_START"
	EvCancelRetry  = "CANCEL_RETRY"
	EvCancelled    = "CANCEL_OK"
)

type Config struct {
	HoldDeadline time.Duration // total time allowed for one Hold, with retries
	RetryMin     time.Duration
	RetryMax     time.Duration
}

type Orchestrator struct {
	store   *Store
	clients map[api.Service]*Client
	cfg     Config
	ctx     context.Context // ends at shutdown
	wg      sync.WaitGroup
}

func New(ctx context.Context, st *Store, clients map[api.Service]*Client, cfg Config) *Orchestrator {
	return &Orchestrator{store: st, clients: clients, cfg: cfg, ctx: ctx}
}

// Wait blocks until all saga goroutines have stopped.
func (o *Orchestrator) Wait() { o.wg.Wait() }

// Submit stores the request and starts its saga in the background.
func (o *Orchestrator) Submit(ctx context.Context, req api.BookingRequest) (string, error) {
	if err := req.Validate(); err != nil {
		return "", err
	}
	id, created, err := o.store.Create(ctx, "TX-"+rand.Text(), req)
	if err != nil || !created {
		return id, err
	}
	o.launch(id, func() error { return o.hold(id, req) })
	return id, nil
}

func (o *Orchestrator) launch(id string, fn func() error) {
	o.wg.Go(func() {
		// On error the saga log still holds the last decision, and recovery
		// continues from there at the next start.
		if err := fn(); err != nil && o.ctx.Err() == nil {
			slog.Error("saga stopped", "tx", id, "err", err)
		}
	})
}

// Recover resumes every unfinished saga. Before the pivot the safe choice is to
// cancel; after it the stored decision is carried out.
func (o *Orchestrator) Recover(ctx context.Context) error {
	open, err := o.store.List(ctx, 0, true)
	if err != nil {
		return err
	}
	for _, t := range open {
		slog.Warn("recovering transaction", "tx", t.ID, "state", t.State)
		ev := []api.Event{{At: time.Now(), Type: EvRecovered, Detail: string(t.State)}}
		o.launch(t.ID, func() error {
			switch t.State {
			case api.TxConfirming:
				if err := o.store.Apply(o.ctx, t.ID, change{events: ev}); err != nil {
					return err
				}
				return o.confirm(t.ID)
			case api.TxCancelling:
				if err := o.store.Apply(o.ctx, t.ID, change{events: ev}); err != nil {
					return err
				}
				return o.cancel(t.ID)
			default:
				err := o.store.Apply(o.ctx, t.ID, change{state: api.TxCancelling, reason: api.CodeRecovered, events: ev})
				if err != nil {
					return err
				}
				return o.cancel(t.ID)
			}
		})
	}
	return nil
}

type holdResult struct {
	step   api.Step
	events []api.Event
}

// hold runs the three Hold requests on three OS threads and decides.
func (o *Orchestrator) hold(id string, req api.BookingRequest) error {
	steps := make([]api.Step, len(api.Services))
	for i, s := range api.Services {
		steps[i] = api.Step{Service: s, Status: api.StepHolding}
	}
	if err := o.store.Apply(o.ctx, id, change{state: api.TxHolding, steps: steps}); err != nil {
		return err
	}

	var ready sync.WaitGroup
	ready.Add(len(api.Services))
	start := make(chan struct{})
	results := make(chan holdResult, len(api.Services)) // buffered: no worker ever blocks
	for _, s := range api.Services {
		go func() {
			// Pinning gives this worker an OS thread of its own.
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			ready.Done()
			<-start
			results <- o.holdWorker(id, o.clients[s], req.Details(s))
		}()
	}
	ready.Wait() // all three threads exist
	began := time.Now()
	close(start)

	// Only the coordinator waits. It logs each answer as it arrives.
	allHeld := true
	var failed api.Service
	var reason string
	for range api.Services {
		r := <-results
		if r.step.Status != api.StepHeld {
			allHeld = false
			if failed == "" {
				failed, reason = r.step.Service, r.step.Reason
			}
		}
		if err := o.store.Apply(o.ctx, id, change{steps: []api.Step{r.step}, events: r.events}); err != nil {
			return err
		}
	}
	took := time.Since(began)

	if allHeld {
		if err := o.store.Apply(o.ctx, id, change{state: api.TxConfirming, hold: took}); err != nil {
			return err
		}
		return o.confirm(id)
	}
	err := o.store.Apply(o.ctx, id, change{state: api.TxCancelling, failed: failed, reason: reason, hold: took})
	if err != nil {
		return err
	}
	return o.cancel(id)
}

// holdWorker retries one Hold until a definite answer or its own deadline. It
// never touches the saga log or another worker.
func (o *Orchestrator) holdWorker(id string, c *Client, details any) (r holdResult) {
	ctx, cancel := context.WithTimeout(o.ctx, o.cfg.HoldDeadline)
	defer cancel()
	began, tid := time.Now(), threadID()
	r.step = api.Step{Service: c.Service, ThreadID: tid}
	log := func(typ, detail string) {
		r.events = append(r.events, api.Event{At: time.Now(), Service: c.Service, Type: typ, Detail: detail, ThreadID: tid})
	}
	finish := func(st api.StepStatus, typ, reason string) holdResult {
		r.step.Status, r.step.Reason = st, reason
		r.step.HoldMS = float64(time.Since(began).Microseconds()) / 1000
		log(typ, reason)
		return r
	}
	log(EvHoldStart, "")

	maybeHeld := false // some attempt may have taken effect without an answer
	delay := o.cfg.RetryMin
	for {
		r.step.Attempts++
		err := c.Hold(ctx, id, details)
		if err == nil {
			return finish(api.StepHeld, EvHeld, "")
		}
		var definite *api.Error
		if errors.As(err, &definite) {
			if maybeHeld {
				return finish(api.StepUnknown, EvRejected, definite.Code)
			}
			return finish(api.StepRejected, EvRejected, definite.Code)
		}
		code := api.CodeInternal
		var ce *callError
		if errors.As(err, &ce) {
			code = ce.code
			maybeHeld = maybeHeld || ce.sent
		}
		if !pause(ctx, delay) {
			if maybeHeld {
				return finish(api.StepUnknown, EvUnknown, code)
			}
			return finish(api.StepUnreachable, EvUnreachable, code)
		}
		delay = min(delay*2, o.cfg.RetryMax)
		log(EvHoldRetry, code)
	}
}

// pause sleeps for d. It returns false when ctx ends, or would end, first.
func pause(ctx context.Context, d time.Duration) bool {
	if end, ok := ctx.Deadline(); ok && time.Until(end) <= d {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// errRefused means a server can no longer confirm, for example because the
// hold expired while the server was cut off.
var errRefused = errors.New("confirm refused")

func (o *Orchestrator) confirm(id string) error {
	t, err := o.store.Get(o.ctx, id)
	if err != nil {
		return err
	}
	// A refusal stops the other confirmations, since all must be compensated.
	ctx, stop := context.WithCancel(o.ctx)
	defer stop()
	err = o.each(t, func(s api.Service) error {
		err := o.untilDone(ctx, id, s, phase{
			status: api.StepConfirming, done: api.StepConfirmed,
			evStart: EvConfirmStart, evRetry: EvConfirmRetry, evDone: EvConfirmed, refusable: true,
			call: o.clients[s].Confirm,
		})
		if errors.Is(err, errRefused) {
			stop()
		}
		return err
	}, func(st api.StepStatus) bool { return st != api.StepConfirmed })
	if errors.Is(err, errRefused) {
		if err := o.store.Apply(o.ctx, id, change{state: api.TxCancelling}); err != nil {
			return err
		}
		return o.cancel(id)
	}
	if err != nil {
		return err
	}
	return o.store.Apply(o.ctx, id, change{state: api.TxConfirmed})
}

// cancel compensates every server that has, or might have, a reservation.
func (o *Orchestrator) cancel(id string) error {
	t, err := o.store.Get(o.ctx, id)
	if err != nil {
		return err
	}
	err = o.each(t, func(s api.Service) error {
		return o.untilDone(o.ctx, id, s, phase{
			status: api.StepCancelling, done: api.StepCancelled,
			evStart: EvCancelStart, evRetry: EvCancelRetry, evDone: EvCancelled,
			call: o.clients[s].Cancel,
		})
	}, api.StepStatus.NeedsCancel)
	if err != nil {
		return err
	}
	return o.store.Apply(o.ctx, id, change{state: api.TxCancelled})
}

// each runs fn in parallel for the steps that need it and joins the errors.
func (o *Orchestrator) each(t api.Transaction, fn func(api.Service) error, needed func(api.StepStatus) bool) error {
	errs := make([]error, len(t.Steps))
	var wg sync.WaitGroup
	for i, st := range t.Steps {
		if needed(st.Status) {
			wg.Go(func() { errs[i] = fn(st.Service) })
		}
	}
	wg.Wait()
	return errors.Join(errs...)
}

type phase struct {
	status, done             api.StepStatus
	evStart, evRetry, evDone string
	refusable                bool
	call                     func(context.Context, string) error
}

// untilDone repeats an idempotent command until the server answers.
func (o *Orchestrator) untilDone(ctx context.Context, id string, s api.Service, p phase) error {
	save := func(st api.StepStatus, typ, reason string) error {
		return o.store.Apply(o.ctx, id, change{
			steps:  []api.Step{{Service: s, Status: st, Reason: reason}},
			events: []api.Event{{At: time.Now(), Service: s, Type: typ, Detail: reason}},
		})
	}
	if err := save(p.status, p.evStart, ""); err != nil {
		return err
	}
	delay, last := o.cfg.RetryMin, ""
	for {
		err := p.call(ctx, id)
		if err == nil {
			return save(p.done, p.evDone, "")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		code := api.CodeInternal
		var definite *api.Error
		var ce *callError
		if errors.As(err, &definite) {
			code = definite.Code
			if p.refusable && (code == api.CodeClosed || code == api.CodeNotFound) {
				err := o.store.Apply(o.ctx, id, change{failed: s, reason: code,
					steps:  []api.Step{{Service: s, Status: p.status, Reason: code}},
					events: []api.Event{{At: time.Now(), Service: s, Type: EvRefused, Detail: code}}})
				if err != nil {
					return err
				}
				return fmt.Errorf("%s: %w", s, errRefused)
			}
		} else if errors.As(err, &ce) {
			code = ce.code
		}
		if code != last { // log a long outage once, not once per retry
			if err := save(p.status, p.evRetry, code); err != nil {
				return err
			}
			last = code
		}
		if !pause(ctx, delay) {
			return ctx.Err()
		}
		delay = min(delay*2, o.cfg.RetryMax)
	}
}
