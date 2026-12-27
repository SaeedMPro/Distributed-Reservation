// Package flight is the domain logic of the flight server.
package flight

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/catalog"
)

// Domain manages seats per route and date. Seats is the seeded capacity.
type Domain struct{ Seats int }

func (Domain) Service() api.Service { return api.Flight }

func (Domain) Schema() string {
	return `CREATE TABLE IF NOT EXISTS flights (
	origin TEXT NOT NULL, destination TEXT NOT NULL, date TEXT NOT NULL,
	capacity INTEGER NOT NULL,
	reserved INTEGER NOT NULL DEFAULT 0 CHECK (reserved BETWEEN 0 AND capacity),
	PRIMARY KEY (origin, destination, date)
);`
}

// Seed keeps the next days filled. Tehran to Kish is always sold out.
func (d Domain) Seed(ctx context.Context, tx *sql.Tx, now time.Time) error {
	st, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO flights(origin,destination,date,capacity) VALUES (?,?,?,?)`)
	if err != nil {
		return err
	}
	defer st.Close()
	for day := range catalog.DaysAhead {
		date := now.AddDate(0, 0, day).Format(api.DateLayout)
		for _, from := range catalog.Cities {
			for _, to := range catalog.Cities {
				if from == to {
					continue
				}
				seats := d.Seats
				if from.Code == "THR" && to.Code == "KIH" {
					seats = 0
				}
				if _, err := st.ExecContext(ctx, from.Code, to.Code, date, seats); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (Domain) Normalise(raw json.RawMessage) (json.RawMessage, error) {
	var d api.FlightDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, api.Errorf(http.StatusBadRequest, api.CodeInvalid, "%v", err)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

func (Domain) Acquire(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.FlightDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	var free int
	err := tx.QueryRowContext(ctx, `SELECT capacity-reserved FROM flights WHERE origin=? AND destination=? AND date=?`,
		d.Origin, d.Destination, d.Date).Scan(&free)
	if err == sql.ErrNoRows {
		return api.Errorf(http.StatusNotFound, api.CodeNoSuchItem, "no flight %s-%s on %s", d.Origin, d.Destination, d.Date)
	}
	if err != nil {
		return err
	}
	if free < 1 {
		return api.Errorf(http.StatusConflict, api.CodeNoCapacity, "flight is full")
	}
	return add(ctx, tx, d, 1)
}

func (Domain) Release(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.FlightDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	return add(ctx, tx, d, -1)
}

func add(ctx context.Context, tx *sql.Tx, d api.FlightDetails, n int) error {
	_, err := tx.ExecContext(ctx, `UPDATE flights SET reserved=reserved+? WHERE origin=? AND destination=? AND date=?`,
		n, d.Origin, d.Destination, d.Date)
	return err
}

func (Domain) Inventory(ctx context.Context, tx *sql.Tx, q url.Values) ([]api.InventoryItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT origin, destination, date, capacity, reserved FROM flights
		WHERE (?1='' OR date=?1) ORDER BY date, origin, destination`, q.Get("date"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []api.InventoryItem{}
	for rows.Next() {
		var from, to, date string
		var it api.InventoryItem
		if err := rows.Scan(&from, &to, &date, &it.Capacity, &it.Reserved); err != nil {
			return nil, err
		}
		it.Key = from + "-" + to + "-" + date
		it.Label = catalog.Name(from) + " به " + catalog.Name(to)
		items = append(items, it)
	}
	return items, rows.Err()
}
