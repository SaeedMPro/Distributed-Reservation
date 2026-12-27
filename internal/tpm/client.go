package tpm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"travelsaga/internal/api"
)

// Client talks to one reservation server.
type Client struct {
	Service        api.Service
	BaseURL        string
	AttemptTimeout time.Duration
	HTTP           *http.Client
}

func NewClient(s api.Service, baseURL string, attempt time.Duration) *Client {
	return &Client{Service: s, BaseURL: strings.TrimRight(baseURL, "/"), AttemptTimeout: attempt,
		HTTP: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 128, IdleConnTimeout: 30 * time.Second}}}
}

// callError describes a request that got no definite answer.
type callError struct {
	code string
	sent bool // a connection existed, so the server may have acted on it
	err  error
}

func (e *callError) Error() string { return e.code + ": " + e.err.Error() }
func (e *callError) Unwrap() error { return e.err }

// do performs one attempt. A 4xx answer becomes an *api.Error (definite),
// anything without a usable answer becomes a *callError (unknown outcome).
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.AttemptTimeout)
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { sent.Store(true) }})

	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	fail := func(err error) error {
		code := api.CodeDisconnected
		switch {
		case !sent.Load():
			code = api.CodeUnreachable
		case errors.Is(err, context.DeadlineExceeded):
			code = api.CodeTimeout
		}
		return &callError{code: code, sent: sent.Load(), err: err}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fail(err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				return fail(err)
			}
		}
		return nil
	}
	e := &api.Error{Status: resp.StatusCode}
	if json.Unmarshal(data, e) != nil || e.Code == "" || resp.StatusCode >= 500 {
		return &callError{code: api.CodeUnavailable, sent: true, err: errors.New(resp.Status + " " + e.Message)}
	}
	return e
}

func (c *Client) Hold(ctx context.Context, id string, details any) error {
	return c.do(ctx, http.MethodPut, "/v1/reservations/"+url.PathEscape(id), details, nil)
}

func (c *Client) Confirm(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/reservations/"+url.PathEscape(id)+"/confirm", nil, nil)
}

func (c *Client) Cancel(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/v1/reservations/"+url.PathEscape(id)+"/cancel", nil, nil)
}

func (c *Client) Inventory(ctx context.Context, filter url.Values) (inv api.Inventory, err error) {
	err = c.do(ctx, http.MethodGet, "/v1/inventory?"+filter.Encode(), nil, &inv)
	return inv, err
}

func (c *Client) SetFault(ctx context.Context, f api.Fault) error {
	return c.do(ctx, http.MethodPut, "/admin/fault", f, nil)
}

// Reservation returns the server's own record of a transaction.
func (c *Client) Reservation(ctx context.Context, id string) (r api.Reservation, err error) {
	err = c.do(ctx, http.MethodGet, "/v1/reservations/"+url.PathEscape(id), nil, &r)
	return r, err
}
