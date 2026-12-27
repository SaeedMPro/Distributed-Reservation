// Package api holds the JSON contract shared by the UI, the TPM and the three
// reservation servers. It contains types only: no service data lives here.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// DateLayout is the wire format of every calendar date.
const DateLayout = "2006-01-02"

type Service string

const (
	Flight     Service = "flight"
	Hotel      Service = "hotel"
	Conference Service = "conference"
)

// Services lists the participants in display order.
var Services = []Service{Flight, Hotel, Conference}

type FlightDetails struct {
	Origin      string `json:"origin"`
	Destination string `json:"destination"`
	Date        string `json:"date"`
}

type HotelDetails struct {
	City     string `json:"city"`
	CheckIn  string `json:"check_in"`
	CheckOut string `json:"check_out"`
}

type ConferenceDetails struct {
	ConferenceID string `json:"conference_id"`
}

// BookingRequest is one integrated reservation. RequestKey makes submission
// idempotent: resending the same key returns the existing transaction.
type BookingRequest struct {
	RequestKey string            `json:"request_key,omitempty"`
	Flight     FlightDetails     `json:"flight"`
	Hotel      HotelDetails      `json:"hotel"`
	Conference ConferenceDetails `json:"conference"`
}

// Details returns the part of the request that belongs to one service.
func (b BookingRequest) Details(s Service) any {
	switch s {
	case Flight:
		return b.Flight
	case Hotel:
		return b.Hotel
	default:
		return b.Conference
	}
}

// ReservationStatus is the state of a reservation inside one server.
type ReservationStatus string

const (
	Held      ReservationStatus = "HELD"
	Confirmed ReservationStatus = "CONFIRMED"
	Cancelled ReservationStatus = "CANCELLED"
	Expired   ReservationStatus = "EXPIRED"
)

type Reservation struct {
	TxID      string            `json:"tx_id"`
	Service   Service           `json:"service"`
	Status    ReservationStatus `json:"status"`
	ExpiresAt time.Time         `json:"expires_at,omitzero"`
	UpdatedAt time.Time         `json:"updated_at"`
}

type InventoryItem struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Capacity int    `json:"capacity"`
	Reserved int    `json:"reserved"`
}

func (i InventoryItem) Available() int { return i.Capacity - i.Reserved }

type Inventory struct {
	Service      Service                   `json:"service"`
	Items        []InventoryItem           `json:"items"`
	Reservations map[ReservationStatus]int `json:"reservations"`
	Fault        Fault                     `json:"fault"`
}

// Fault configures simulated behaviour of a server (demo and tests only).
type Fault struct {
	Mode    FaultMode `json:"mode"`
	Op      string    `json:"op,omitempty"`       // hold, confirm, cancel; empty means hold
	DelayMS int       `json:"delay_ms,omitempty"` // for delay
	Count   int       `json:"count,omitempty"`    // number of requests affected; 0 means unlimited
}

type FaultMode string

const (
	FaultNormal       FaultMode = "normal"
	FaultFail         FaultMode = "fail"
	FaultDelay        FaultMode = "delay"
	FaultDropResponse FaultMode = "drop_response"
)

// TxState is the state of the whole saga.
type TxState string

const (
	TxCreated    TxState = "CREATED"
	TxHolding    TxState = "HOLDING"
	TxConfirming TxState = "CONFIRMING"
	TxConfirmed  TxState = "CONFIRMED"
	TxCancelling TxState = "CANCELLING"
	TxCancelled  TxState = "CANCELLED"
)

func (s TxState) Final() bool { return s == TxConfirmed || s == TxCancelled }

// StepStatus is the TPM's view of one participant.
type StepStatus string

const (
	StepPending     StepStatus = "PENDING"
	StepHolding     StepStatus = "HOLDING"
	StepHeld        StepStatus = "HELD"
	StepRejected    StepStatus = "REJECTED"    // definite refusal: nothing is reserved
	StepUnreachable StepStatus = "UNREACHABLE" // no request ever reached the server
	StepUnknown     StepStatus = "UNKNOWN"     // no answer: the server may hold a reservation
	StepConfirming  StepStatus = "CONFIRMING"
	StepConfirmed   StepStatus = "CONFIRMED"
	StepCancelling  StepStatus = "CANCELLING"
	StepCancelled   StepStatus = "CANCELLED"
)

// NeedsCancel reports whether the server might own a reservation.
func (s StepStatus) NeedsCancel() bool {
	return s != StepRejected && s != StepUnreachable && s != StepCancelled
}

type Step struct {
	Service  Service    `json:"service"`
	Status   StepStatus `json:"status"`
	Reason   string     `json:"reason,omitempty"`
	Attempts int        `json:"attempts"`
	ThreadID int        `json:"thread_id,omitempty"`
	HoldMS   float64    `json:"hold_ms"`
}

type Event struct {
	At       time.Time `json:"at"`
	Service  Service   `json:"service,omitempty"`
	Type     string    `json:"type"`
	Detail   string    `json:"detail,omitempty"`
	ThreadID int       `json:"thread_id,omitempty"`
}

type Transaction struct {
	ID            string         `json:"id"`
	State         TxState        `json:"state"`
	Request       BookingRequest `json:"request"`
	FailedService Service        `json:"failed_service,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	HoldMS        float64        `json:"hold_ms"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	Steps         []Step         `json:"steps"`
	Events        []Event        `json:"events,omitempty"`
}

// Error codes. The UI translates them, so messages stay in English.
const (
	CodeInvalid       = "INVALID_REQUEST"
	CodeNotFound      = "NOT_FOUND"
	CodeNoSuchItem    = "NO_SUCH_ITEM"
	CodeNoCapacity    = "NO_CAPACITY"
	CodeMismatch      = "ID_REUSED"
	CodeClosed        = "RESERVATION_CLOSED"
	CodeInjected      = "SIMULATED_FAILURE"
	CodeTimeout       = "TIMEOUT"
	CodeDisconnected  = "CONNECTION_LOST"
	CodeUnreachable   = "SERVER_UNREACHABLE"
	CodeRecovered     = "TPM_RESTARTED"
	CodeUnavailable   = "UNAVAILABLE"
	CodeInternal      = "INTERNAL"
	maxBody           = 64 << 10
	contentTypeHeader = "Content-Type"
)

// Error is both the wire format of a failure and a Go error.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Errorf(status int, code, format string, a ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set(contentTypeHeader, "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func WriteError(w http.ResponseWriter, err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = Errorf(http.StatusInternalServerError, CodeInternal, "%v", err)
	}
	WriteJSON(w, e.Status, e)
}

// ReadJSON decodes a bounded request body and rejects unknown fields.
func ReadJSON(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return Errorf(http.StatusBadRequest, CodeInvalid, "bad JSON: %v", err)
	}
	return nil
}
