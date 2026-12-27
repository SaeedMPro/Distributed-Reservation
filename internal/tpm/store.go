package tpm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/sqlitex"
)

const schema = `
CREATE TABLE IF NOT EXISTS transactions (
	id TEXT PRIMARY KEY,
	request_key TEXT UNIQUE,
	state TEXT NOT NULL,
	request TEXT NOT NULL,
	failed_service TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	hold_us INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS transactions_created ON transactions(created_at);
CREATE INDEX IF NOT EXISTS transactions_state ON transactions(state);
CREATE TABLE IF NOT EXISTS steps (
	tx_id TEXT NOT NULL REFERENCES transactions(id),
	service TEXT NOT NULL,
	status TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	thread_id INTEGER NOT NULL DEFAULT 0,
	hold_us INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (tx_id, service)
);
CREATE TABLE IF NOT EXISTS events (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	tx_id TEXT NOT NULL REFERENCES transactions(id),
	at INTEGER NOT NULL,
	service TEXT NOT NULL,
	type TEXT NOT NULL,
	detail TEXT NOT NULL,
	thread_id INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS events_tx ON events(tx_id, at);
`

// Store is the durable saga log.
type Store struct{ db *sql.DB }

func OpenStore(path string) (*Store, error) {
	db, err := sqlitex.Open(path, schema)
	if err != nil {
		return nil, err
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// change is one atomic update of the saga log. Zero fields are left alone.
type change struct {
	state  api.TxState
	failed api.Service
	reason string
	hold   time.Duration
	steps  []api.Step // status and reason always; attempts, thread, time when set
	events []api.Event
}

func (s *Store) Apply(ctx context.Context, id string, c change) error {
	return sqlitex.Tx(ctx, s.db, func(tx *sql.Tx) error { return apply(ctx, tx, id, c) })
}

func apply(ctx context.Context, tx *sql.Tx, id string, c change) error {
	now := time.Now()
	if c.state != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE transactions SET state=? WHERE id=?`, c.state, id); err != nil {
			return err
		}
		c.events = append(c.events, api.Event{At: now, Type: EvState, Detail: string(c.state)})
	}
	if _, err := tx.ExecContext(ctx, `UPDATE transactions SET updated_at=?,
		failed_service=CASE WHEN failed_service='' THEN ? ELSE failed_service END,
		reason=CASE WHEN reason='' THEN ? ELSE reason END,
		hold_us=MAX(hold_us,?) WHERE id=?`,
		now.UnixMicro(), c.failed, c.reason, c.hold.Microseconds(), id); err != nil {
		return err
	}
	for _, st := range c.steps {
		if _, err := tx.ExecContext(ctx, `UPDATE steps SET status=?, reason=?, attempts=MAX(attempts,?),
			thread_id=MAX(thread_id,?), hold_us=MAX(hold_us,?) WHERE tx_id=? AND service=?`,
			st.Status, st.Reason, st.Attempts, st.ThreadID, int64(st.HoldMS*1000), id, st.Service); err != nil {
			return err
		}
	}
	for _, e := range c.events {
		if _, err := tx.ExecContext(ctx, `INSERT INTO events(tx_id,at,service,type,detail,thread_id) VALUES (?,?,?,?,?,?)`,
			id, e.At.UnixMicro(), e.Service, e.Type, e.Detail, e.ThreadID); err != nil {
			return err
		}
	}
	return nil
}

// Create stores a new transaction. When the request key was seen before it
// returns the earlier transaction id and created=false.
func (s *Store) Create(ctx context.Context, id string, req api.BookingRequest) (txID string, created bool, err error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", false, err
	}
	err = sqlitex.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if req.RequestKey != "" {
			var old string
			err := tx.QueryRowContext(ctx, `SELECT id, request FROM transactions WHERE request_key=?`, req.RequestKey).Scan(&txID, &old)
			if err == nil {
				if old != string(body) {
					return api.Errorf(http.StatusUnprocessableEntity, api.CodeMismatch, "request key was used with other details")
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		now := time.Now()
		if _, err := tx.ExecContext(ctx, `INSERT INTO transactions(id,request_key,state,request,created_at,updated_at)
			VALUES (?,NULLIF(?,''),?,?,?,?)`, id, req.RequestKey, api.TxCreated, body, now.UnixMicro(), now.UnixMicro()); err != nil {
			return err
		}
		for _, sv := range api.Services {
			if _, err := tx.ExecContext(ctx, `INSERT INTO steps(tx_id,service,status) VALUES (?,?,?)`, id, sv, api.StepPending); err != nil {
				return err
			}
		}
		txID, created = id, true
		return apply(ctx, tx, id, change{events: []api.Event{{At: now, Type: EvState, Detail: string(api.TxCreated)}}})
	})
	return txID, created, err
}

const txColumns = `id, state, request, failed_service, reason, hold_us, created_at, updated_at`

func scanTx(scan func(...any) error) (t api.Transaction, err error) {
	var req []byte
	var hold, created, updated int64
	if err = scan(&t.ID, &t.State, &req, &t.FailedService, &t.Reason, &hold, &created, &updated); err != nil {
		return t, err
	}
	t.HoldMS = float64(hold) / 1000
	t.CreatedAt, t.UpdatedAt = time.UnixMicro(created), time.UnixMicro(updated)
	return t, json.Unmarshal(req, &t.Request)
}

func loadSteps(ctx context.Context, tx *sql.Tx, id string) ([]api.Step, error) {
	rows, err := tx.QueryContext(ctx, `SELECT service, status, reason, attempts, thread_id, hold_us FROM steps WHERE tx_id=? ORDER BY rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []api.Step
	for rows.Next() {
		var st api.Step
		var us int64
		if err := rows.Scan(&st.Service, &st.Status, &st.Reason, &st.Attempts, &st.ThreadID, &us); err != nil {
			return nil, err
		}
		st.HoldMS = float64(us) / 1000
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id string) (t api.Transaction, err error) {
	err = sqlitex.Tx(ctx, s.db, func(tx *sql.Tx) error {
		t, err = scanTx(tx.QueryRowContext(ctx, `SELECT `+txColumns+` FROM transactions WHERE id=?`, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return api.Errorf(http.StatusNotFound, api.CodeNotFound, "no transaction %s", id)
		}
		if err != nil {
			return err
		}
		if t.Steps, err = loadSteps(ctx, tx, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT at, service, type, detail, thread_id FROM events WHERE tx_id=? ORDER BY at, seq`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e api.Event
			var at int64
			if err := rows.Scan(&at, &e.Service, &e.Type, &e.Detail, &e.ThreadID); err != nil {
				return err
			}
			e.At = time.UnixMicro(at)
			t.Events = append(t.Events, e)
		}
		return rows.Err()
	})
	return t, err
}

// List returns transactions without events, newest first. With unfinished set
// it returns every transaction that still needs work.
func (s *Store) List(ctx context.Context, limit int, unfinished bool) (out []api.Transaction, err error) {
	err = sqlitex.Tx(ctx, s.db, func(tx *sql.Tx) error {
		q, args := ` ORDER BY created_at DESC LIMIT ?`, []any{limit}
		if unfinished {
			q, args = ` WHERE state NOT IN (?,?) ORDER BY created_at`, []any{api.TxConfirmed, api.TxCancelled}
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+txColumns+` FROM transactions`+q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		out = []api.Transaction{}
		for rows.Next() {
			t, err := scanTx(rows.Scan)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out {
			if out[i].Steps, err = loadSteps(ctx, tx, out[i].ID); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}
