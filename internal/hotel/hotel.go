// Package hotel is the domain logic of the hotel server.
package hotel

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

// Domain manages rooms per city and night. Rooms is the seeded capacity.
type Domain struct{ Rooms int }

func (Domain) Service() api.Service { return api.Hotel }

func (Domain) Schema() string {
	return `CREATE TABLE IF NOT EXISTS room_nights (
	city TEXT NOT NULL, night TEXT NOT NULL,
	capacity INTEGER NOT NULL,
	reserved INTEGER NOT NULL DEFAULT 0 CHECK (reserved BETWEEN 0 AND capacity),
	PRIMARY KEY (city, night)
);`
}

// Seed keeps the next nights filled. Tabriz is always sold out.
func (d Domain) Seed(ctx context.Context, tx *sql.Tx, now time.Time) error {
	for day := range catalog.DaysAhead + api.MaxNights {
		night := now.AddDate(0, 0, day).Format(api.DateLayout)
		for _, c := range catalog.Cities {
			rooms := d.Rooms
			if c.Code == "TBZ" {
				rooms = 0
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO room_nights(city,night,capacity) VALUES (?,?,?)`,
				c.Code, night, rooms); err != nil {
				return err
			}
		}
	}
	return nil
}

func (Domain) Normalise(raw json.RawMessage) (json.RawMessage, error) {
	var d api.HotelDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, api.Errorf(http.StatusBadRequest, api.CodeInvalid, "%v", err)
	}
	if _, err := d.Nights(); err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

// Acquire takes one room for every night. The caller's transaction rolls back
// the earlier nights when a later one is full.
func (Domain) Acquire(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.HotelDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	nights, err := d.Nights()
	if err != nil {
		return err
	}
	for _, n := range nights {
		var free int
		err := tx.QueryRowContext(ctx, `SELECT capacity-reserved FROM room_nights WHERE city=? AND night=?`, d.City, n).Scan(&free)
		if err == sql.ErrNoRows {
			return api.Errorf(http.StatusNotFound, api.CodeNoSuchItem, "no rooms offered in %s on %s", d.City, n)
		}
		if err != nil {
			return err
		}
		if free < 1 {
			return api.Errorf(http.StatusConflict, api.CodeNoCapacity, "hotel is full on %s", n)
		}
	}
	return add(ctx, tx, d.City, nights, 1)
}

func (Domain) Release(ctx context.Context, tx *sql.Tx, raw json.RawMessage) error {
	var d api.HotelDetails
	if err := json.Unmarshal(raw, &d); err != nil {
		return err
	}
	nights, err := d.Nights()
	if err != nil {
		return err
	}
	return add(ctx, tx, d.City, nights, -1)
}

func add(ctx context.Context, tx *sql.Tx, city string, nights []string, delta int) error {
	for _, n := range nights {
		if _, err := tx.ExecContext(ctx, `UPDATE room_nights SET reserved=reserved+? WHERE city=? AND night=?`, delta, city, n); err != nil {
			return err
		}
	}
	return nil
}

func (Domain) Inventory(ctx context.Context, tx *sql.Tx, q url.Values) ([]api.InventoryItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT city, night, capacity, reserved FROM room_nights
		WHERE (?1='' OR night=?1) ORDER BY night, city`, q.Get("date"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []api.InventoryItem{}
	for rows.Next() {
		var city, night string
		var it api.InventoryItem
		if err := rows.Scan(&city, &night, &it.Capacity, &it.Reserved); err != nil {
			return nil, err
		}
		it.Key, it.Label = city+"-"+night, catalog.Name(city)
		items = append(items, it)
	}
	return items, rows.Err()
}
