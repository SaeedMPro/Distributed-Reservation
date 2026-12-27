// Package participant implements the Hold/Confirm/Cancel protocol that every
// reservation server speaks. Each server process has its own Engine, database
// and Domain.
package participant

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/sqlitex"
)

// Domain is the part that differs between flight, hotel and conference.
type Domain interface {
	Service() api.Service
	Schema() string
	// Seed adds missing demo inventory and must be safe to repeat.
	Seed(ctx context.Context, tx *sql.Tx, now time.Time) error
	// Normalise validates details and returns their canonical JSON.
	Normalise(raw json.RawMessage) (json.RawMessage, error)
	// Acquire takes capacity or returns an *api.Error. Release gives it back.
	Acquire(ctx context.Context, tx *sql.Tx, details json.RawMessage) error
	Release(ctx context.Context, tx *sql.Tx, details json.RawMessage) error
	Inventory(ctx context.Context, tx *sql.Tx, filter url.Values) ([]api.InventoryItem, error)
}

const schema = `
CREATE TABLE IF NOT EXISTS reservations (
	tx_id      TEXT PRIMARY KEY,
	status     TEXT NOT NULL,
	details    BLOB NOT NULL,
	expires_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS reservations_expiry ON reservations(status, expires_at);
`

type Engine struct {
	db     *sql.DB
	domain Domain
	ttl    time.Duration
	now    func() time.Time
}

func Open(path string, d Domain, ttl time.Duration) (*Engine, error) {
	db, err := sqlitex.Open(path, schema+d.Schema())
	if err != nil {
		return nil, err
	}
	e := &Engine{db: db, domain: d, ttl: ttl, now: time.Now}
	err = sqlitex.Tx(context.Background(), db, func(tx *sql.Tx) error {
		return d.Seed(context.Background(), tx, e.now())
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return e, nil
}

func (e *Engine) Close() error { return e.db.Close() }

type row struct {
	api.Reservation
	details json.RawMessage
}

func (e *Engine) load(ctx context.Context, tx *sql.Tx, id string) (*row, error) {
	r := &row{Reservation: api.Reservation{TxID: id, Service: e.domain.Service()}}
	var exp, upd int64
	var details []byte
	err := tx.QueryRowContext(ctx, `SELECT status, details, expires_at, updated_at FROM reservations WHERE tx_id=?`, id).
		Scan(&r.Status, &details, &exp, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.details = details
	r.ExpiresAt, r.UpdatedAt = time.UnixMilli(exp), time.UnixMilli(upd)
	return r, nil
}

func (e *Engine) setStatus(ctx context.Context, tx *sql.Tx, r *row, s api.ReservationStatus) error {
	r.Status, r.UpdatedAt = s, e.now()
	_, err := tx.ExecContext(ctx, `UPDATE reservations SET status=?, updated_at=? WHERE tx_id=?`,
		s, r.UpdatedAt.UnixMilli(), r.TxID)
	return err
}

func (e *Engine) insert(ctx context.Context, tx *sql.Tx, id string, s api.ReservationStatus, details json.RawMessage) (*row, error) {
	now := e.now()
	r := &row{details: details, Reservation: api.Reservation{
		TxID: id, Service: e.domain.Service(), Status: s, ExpiresAt: now.Add(e.ttl), UpdatedAt: now}}
	_, err := tx.ExecContext(ctx, `INSERT INTO reservations VALUES (?,?,?,?,?)`,
		id, s, []byte(details), r.ExpiresAt.UnixMilli(), now.UnixMilli())
	return r, err
}

func closed(r *row) error {
	return api.Errorf(http.StatusConflict, api.CodeClosed, "reservation %s is %s", r.TxID, r.Status)
}

// Hold reserves capacity temporarily. Repeating it returns the existing
// reservation, and a Hold that arrives after its Cancel is refused.
func (e *Engine) Hold(ctx context.Context, id string, raw json.RawMessage) (res api.Reservation, err error) {
	details, err := e.domain.Normalise(raw)
	if err != nil {
		return res, err
	}
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		r, err := e.load(ctx, tx, id)
		if err != nil {
			return err
		}
		if r != nil {
			if r.Status == api.Cancelled || r.Status == api.Expired {
				return closed(r)
			}
			if !bytes.Equal(r.details, details) {
				return api.Errorf(http.StatusUnprocessableEntity, api.CodeMismatch, "%s was used with other details", id)
			}
			res = r.Reservation
			return nil
		}
		if err := e.domain.Acquire(ctx, tx, details); err != nil {
			return err
		}
		r, err = e.insert(ctx, tx, id, api.Held, details)
		if err == nil {
			res = r.Reservation
		}
		return err
	})
	return res, err
}

// Confirm makes a held reservation permanent.
func (e *Engine) Confirm(ctx context.Context, id string) (res api.Reservation, err error) {
	var refusal error
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		r, err := e.load(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case r == nil:
			return api.Errorf(http.StatusNotFound, api.CodeNotFound, "no reservation %s", id)
		case r.Status == api.Held && !e.now().Before(r.ExpiresAt):
			// The sweeper has not run yet, but the hold is already over.
			if err := e.release(ctx, tx, r, api.Expired); err != nil {
				return err
			}
			refusal = closed(r)
			return nil // commit the expiry
		case r.Status == api.Held:
			if err := e.setStatus(ctx, tx, r, api.Confirmed); err != nil {
				return err
			}
		case r.Status != api.Confirmed:
			return closed(r)
		}
		res = r.Reservation
		return nil
	})
	if err == nil {
		err = refusal
	}
	return res, err
}

// Cancel is the compensating action and always succeeds. For an unknown id it
// stores a tombstone so that a delayed Hold cannot reserve anything later.
func (e *Engine) Cancel(ctx context.Context, id string) (res api.Reservation, err error) {
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		r, err := e.load(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case r == nil:
			r, err = e.insert(ctx, tx, id, api.Cancelled, json.RawMessage{})
		case r.Status == api.Held || r.Status == api.Confirmed:
			err = e.release(ctx, tx, r, api.Cancelled)
		}
		if err == nil {
			res = r.Reservation
		}
		return err
	})
	return res, err
}

func (e *Engine) release(ctx context.Context, tx *sql.Tx, r *row, to api.ReservationStatus) error {
	if err := e.domain.Release(ctx, tx, r.details); err != nil {
		return err
	}
	return e.setStatus(ctx, tx, r, to)
}

func (e *Engine) Get(ctx context.Context, id string) (res api.Reservation, err error) {
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		r, err := e.load(ctx, tx, id)
		if err != nil {
			return err
		}
		if r == nil {
			return api.Errorf(http.StatusNotFound, api.CodeNotFound, "no reservation %s", id)
		}
		res = r.Reservation
		return nil
	})
	return res, err
}

// Sweep releases every hold whose time is over and returns how many it closed.
func (e *Engine) Sweep(ctx context.Context) (n int, err error) {
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT tx_id FROM reservations WHERE status=? AND expires_at<=?`,
			api.Held, e.now().UnixMilli())
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := e.load(ctx, tx, id)
			if err != nil {
				return err
			}
			if err := e.release(ctx, tx, r, api.Expired); err != nil {
				return err
			}
		}
		n = len(ids)
		return nil
	})
	return n, err
}

// RunSweeper calls Sweep periodically until ctx ends.
func (e *Engine) RunSweeper(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := e.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Error("sweep failed", "err", err)
		} else if n > 0 {
			slog.Info("expired holds released", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *Engine) Inventory(ctx context.Context, filter url.Values) (inv api.Inventory, err error) {
	inv.Service = e.domain.Service()
	inv.Reservations = map[api.ReservationStatus]int{}
	err = sqlitex.Tx(ctx, e.db, func(tx *sql.Tx) error {
		if inv.Items, err = e.domain.Inventory(ctx, tx, filter); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT status, COUNT(*) FROM reservations GROUP BY status`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s api.ReservationStatus
			var n int
			if err := rows.Scan(&s, &n); err != nil {
				return err
			}
			inv.Reservations[s] = n
		}
		return rows.Err()
	})
	return inv, err
}
