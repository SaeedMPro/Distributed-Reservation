# API reference

This page describes every endpoint, what it accepts and what it returns. In the examples, IDs are shortened, and `YYYY-MM-DD` and `<time>` stand for real values. Times are in UTC, in RFC 3339 format.

| Section | Use it to find |
|---|---|
| [All endpoints](#all-endpoints) | A map of the whole system |
| [The calls behind one booking](#the-calls-behind-one-booking) | The order of the HTTP calls |
| [TPM](#tpm) | How to start and read a transaction |
| [Flight, hotel and conference servers](#flight-hotel-and-conference-servers) | Hold, Confirm and Cancel |
| [Errors](#errors) | Error codes and their meaning |
| [Simulated faults](#simulated-faults) | How to make a server fail on purpose |
| [Try it yourself](#try-it-yourself) | Commands to run |

## All endpoints

![Map of all endpoints](images/endpoints.svg)

With Docker, only the user interface is reachable from your computer, on port 8080. The TPM and the servers are reachable only inside the Docker network. With `make run`, all five ports are open.

The map shows the normal status codes. Any service may also return 500 for an internal error. The user interface returns 502 when it cannot reach the TPM.

## The calls behind one booking

![HTTP calls of a successful booking](images/api-calls.svg)

The TPM replies with 202 before the booking is finished. The browser then asks for the status every second until the final state is reached.

## TPM

### Start a booking

`POST /v1/transactions`

```json
{
  "request_key": "demo-key-1",
  "flight":     { "origin": "THR", "destination": "MHD", "date": "YYYY-MM-DD" },
  "hotel":      { "city": "MHD", "check_in": "YYYY-MM-DD", "check_out": "YYYY-MM-DD" },
  "conference": { "conference_id": "CONF-DS" }
}
```

| Field | Rule |
|---|---|
| `request_key` | Optional, up to 100 characters. Sending the same key again returns the same transaction |
| `origin`, `destination` | City codes: THR, MHD, SYZ, IFN, TBZ, KIH. They must differ |
| `date`, `check_in`, `check_out` | `YYYY-MM-DD`. Check out must be after check in, at most 30 nights |
| `conference_id` | CONF-DS, CONF-DB, CONF-NET, CONF-SE or CONF-FULL |

The TPM checks only that the fields are well formed. Whether a city or conference exists is decided by its server.

| Status | Body | When |
|---|---|---|
| 202 | `{"id": "TX-5LQN..."}` and a `Location` header | Accepted, or already accepted with this key |
| 400 | `INVALID_REQUEST` | A field is missing, wrong or unknown |
| 422 | `ID_REUSED` | The key was used with different details |

### Read a transaction

`GET /v1/transactions/{id}`

```json
{
  "id": "TX-5LQN...",
  "state": "CONFIRMED",
  "request": { "...": "the original request" },
  "hold_ms": 6.1,
  "created_at": "<time>",
  "updated_at": "<time>",
  "steps": [
    { "service": "flight", "status": "CONFIRMED", "attempts": 1, "thread_id": 12345, "hold_ms": 1.0 }
  ],
  "events": [
    { "at": "<time>", "service": "flight", "type": "HOLD_START", "thread_id": 12345 }
  ]
}
```

`steps` always has three entries, one per server. The example shows one. A failed transaction also has `failed_service` and `reason`.

| Field | Possible values |
|---|---|
| `state` | `CREATED`, `HOLDING`, `CONFIRMING`, `CONFIRMED`, `CANCELLING`, `CANCELLED` |
| `steps[].status` | `PENDING`, `HOLDING`, `HELD`, `REJECTED`, `UNREACHABLE`, `UNKNOWN`, `CONFIRMING`, `CONFIRMED`, `CANCELLING`, `CANCELLED` |

`GET /v1/transactions` returns the same objects in a list, without `events`. `GET /v1/inventory` returns the inventory of each server that answers; `?date=YYYY-MM-DD` limits flights and hotel nights to one day.

## Flight, hotel and conference servers

All three have the same contract. Only the body of Hold differs. Confirm and Cancel have no body.

| Server | Body of Hold |
|---|---|
| Flight | `{"origin": "THR", "destination": "MHD", "date": "YYYY-MM-DD"}` |
| Hotel | `{"city": "MHD", "check_in": "YYYY-MM-DD", "check_out": "YYYY-MM-DD"}` |
| Conference | `{"conference_id": "CONF-DS"}` |

A successful Hold, Confirm or Cancel returns 200 and the reservation:

```json
{
  "tx_id": "TX-1",
  "service": "flight",
  "status": "HELD",
  "expires_at": "<time>",
  "updated_at": "<time>"
}
```

`status` is `HELD`, `CONFIRMED`, `CANCELLED` or `EXPIRED`. `expires_at` matters only while the status is `HELD`.

### What each command does in each state

| Current state | Hold | Confirm | Cancel |
|---|---|---|---|
| No reservation | 200 `HELD`, or an error | 404 `NOT_FOUND` | 200 `CANCELLED`, blocks a late Hold |
| `HELD` | 200 `HELD`, nothing changes | 200 `CONFIRMED` | 200 `CANCELLED`, capacity released |
| `CONFIRMED` | 200 `CONFIRMED`, nothing changes | 200 `CONFIRMED`, nothing changes | 200 `CANCELLED`, capacity released |
| `CANCELLED` | 409 `RESERVATION_CLOSED` | 409 `RESERVATION_CLOSED` | 200 `CANCELLED`, nothing changes |
| `EXPIRED` | 409 `RESERVATION_CLOSED` | 409 `RESERVATION_CLOSED` | 200 `EXPIRED`, nothing changes |

This table is why retries are safe. Repeating a command never reserves or releases capacity twice.

### How the TPM reads the reply to Hold

![How the TPM reads the reply to Hold](images/hold-outcomes.svg)

Confirm and Cancel are repeated until the server answers. The wait between attempts starts at 0.1 seconds and grows to 3 seconds. If Confirm is refused with `RESERVATION_CLOSED` or `NOT_FOUND`, the TPM cancels all three bookings.

## Errors

Every JSON error has the same shape:

```json
{ "code": "NO_CAPACITY", "message": "flight is full" }
```

| Code | Status | Meaning |
|---|---|---|
| `INVALID_REQUEST` | 400 | The request is not well formed |
| `NOT_FOUND` | 404 | No such transaction or reservation |
| `NO_SUCH_ITEM` | 404 | No such flight, hotel night or conference |
| `NO_CAPACITY` | 409 | It exists, but it is full |
| `RESERVATION_CLOSED` | 409 | Already cancelled or expired |
| `ID_REUSED` | 422 | The same ID or key was sent with different details |
| `SIMULATED_FAILURE` | 409 or 503 | Set on the test page: 409 for Hold, 503 for Confirm and Cancel |
| `INTERNAL` | 500 | Unexpected error |

The TPM adds four reasons of its own when a server gives no usable answer: `TIMEOUT`, `CONNECTION_LOST`, `SERVER_UNREACHABLE` and `UNAVAILABLE` (a 5xx reply). A transaction cancelled because the TPM restarted has the reason `TPM_RESTARTED`.

## Simulated faults

`PUT /admin/fault` exists on the three servers only with `DEMO_MODE`.

```json
{ "mode": "delay", "op": "hold", "delay_ms": 6000, "count": 0 }
```

| Field | Values |
|---|---|
| `mode` | `normal`, `fail`, `delay`, `drop_response` (does the work, then drops the connection) |
| `op` | `hold` (default), `confirm`, `cancel` |
| `delay_ms` | 0 to 60000, used by `delay` |
| `count` | Number of requests affected; 0 means no limit |

## Try it yourself

Run `make run` in one terminal, then use another one. Choose a date within the next 60 days.

```bash
DATE=$(date -d '+7 days' +%F)

# Hold, confirm and cancel a seat directly on the flight server
curl -i -X PUT localhost:8101/v1/reservations/TEST-1 \
  -d "{\"origin\":\"THR\",\"destination\":\"MHD\",\"date\":\"$DATE\"}"
curl -i -X POST localhost:8101/v1/reservations/TEST-1/confirm
curl -i -X POST localhost:8101/v1/reservations/TEST-1/cancel

# Latest transactions of the TPM
curl -s localhost:8090/v1/transactions
```
