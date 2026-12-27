package api

import (
	"net/http"
	"strings"
	"time"
)

func invalid(format string, a ...any) error {
	return Errorf(http.StatusBadRequest, CodeInvalid, format, a...)
}

func (d FlightDetails) Validate() error {
	if d.Origin == "" || d.Destination == "" {
		return invalid("origin and destination are required")
	}
	if d.Origin == d.Destination {
		return invalid("origin and destination must differ")
	}
	if _, err := time.Parse(DateLayout, d.Date); err != nil {
		return invalid("flight date must be YYYY-MM-DD")
	}
	return nil
}

// MaxNights bounds one hotel stay.
const MaxNights = 30

// Nights lists every night of the stay. The departure date is not a night.
func (d HotelDetails) Nights() ([]string, error) {
	if d.City == "" {
		return nil, invalid("hotel city is required")
	}
	in, err1 := time.Parse(DateLayout, d.CheckIn)
	out, err2 := time.Parse(DateLayout, d.CheckOut)
	if err1 != nil || err2 != nil {
		return nil, invalid("hotel dates must be YYYY-MM-DD")
	}
	if !out.After(in) {
		return nil, invalid("check out must be after check in")
	}
	if out.Sub(in) > MaxNights*24*time.Hour {
		return nil, invalid("a stay is limited to %d nights", MaxNights)
	}
	var nights []string
	for n := in; n.Before(out); n = n.AddDate(0, 0, 1) {
		nights = append(nights, n.Format(DateLayout))
	}
	return nights, nil
}

func (d ConferenceDetails) Validate() error {
	if strings.TrimSpace(d.ConferenceID) == "" {
		return invalid("conference id is required")
	}
	return nil
}

func (b BookingRequest) Validate() error {
	if len(b.RequestKey) > 100 {
		return invalid("request key is too long")
	}
	if err := b.Flight.Validate(); err != nil {
		return err
	}
	if _, err := b.Hotel.Nights(); err != nil {
		return err
	}
	return b.Conference.Validate()
}
