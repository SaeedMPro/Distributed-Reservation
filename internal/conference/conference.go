// Package conference is the domain logic of the conference server.
package conference

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"travelsaga/internal/api"
)

// Domain manages tickets per conference. Tickets is the seeded capacity.
type Domain struct{ Tickets int }

func (Domain) Service() api.Service { return api.Conference }

func (Domain) Schema() string {
	return `CREATE TABLE IF NOT EXISTS conferences (
	id TEXT PRIMARY KEY, title TEXT NOT NULL,
	capacity INTEGER NOT NULL,
	reserved INTEGER NOT NULL DEFAULT 0 CHECK (reserved BETWEEN 0 AND capacity)
);`
}

// Seed adds the demo conferences and refreshes the titles of existing ones. CONF-FULL is always sold out.
func (d Domain) Seed(ctx context.Context, tx *sql.Tx, _ time.Time) error {
	for _, c := range []struct {
		id, title string
		tickets   int
	}{
		{"CONF-DS", "کنفرانس سامانه‌های توزیع‌شده", d.Tickets},
		{"CONF-DB", "کنفرانس پایگاه داده", d.Tickets},
		{"CONF-NET", "کنفرانس شبکه‌های رایانه‌ای", d.Tickets},
		{"CONF-SE", "کنفرانس مهندسی نرم‌افزار", d.Tickets},
		{"CONF-FULL", "کنفرانس هوش مصنوعی", 0},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO conferences(id,title,capacity) VALUES (?,?,?)
			ON CONFLICT(id) DO UPDATE SET title=excluded.title`, c.id, c.title, c.tickets); err != nil {
			return err
		}
	}
	return nil
}

func (Domain) Normalise(raw json.RawMessage) (json.RawMessage, error) {
	var d api.ConferenceDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, api.Errorf(http.StatusBadRequest, api.CodeInvalid, "%v", err)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	d.ConferenceID = strings.ToUpper(strings.TrimSpace(d.ConferenceID))
	return json.Marshal(d)
}

func (Domain) Acquire(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.ConferenceDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	var free int
	err := tx.QueryRowContext(ctx, `SELECT capacity-reserved FROM conferences WHERE id=?`, d.ConferenceID).Scan(&free)
	if err == sql.ErrNoRows {
		return api.Errorf(http.StatusNotFound, api.CodeNoSuchItem, "no conference %s", d.ConferenceID)
	}
	if err != nil {
		return err
	}
	if free < 1 {
		return api.Errorf(http.StatusConflict, api.CodeNoCapacity, "conference is full")
	}
	return add(ctx, tx, d.ConferenceID, 1)
}

func (Domain) Release(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.ConferenceDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	return add(ctx, tx, d.ConferenceID, -1)
}

func add(ctx context.Context, tx *sql.Tx, id string, n int) error {
	_, err := tx.ExecContext(ctx, `UPDATE conferences SET reserved=reserved+? WHERE id=?`, n, id)
	return err
}

func (Domain) Inventory(ctx context.Context, tx *sql.Tx, _ url.Values) ([]api.InventoryItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, title, capacity, reserved FROM conferences ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []api.InventoryItem{}
	for rows.Next() {
		var it api.InventoryItem
		if err := rows.Scan(&it.Key, &it.Label, &it.Capacity, &it.Reserved); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}
