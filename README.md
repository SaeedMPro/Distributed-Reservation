# Distributed Reservation

A distributed system that books a flight, a hotel room and a conference ticket at the same time. Either all three are confirmed, or none of them is kept. It is written in Go and uses an orchestrated saga.

![How the parts communicate](docs/images/communication.svg)

1. The user submits one form.
2. The Transaction Processing Monitor (TPM) asks all three servers, in parallel, to **hold** a place.
3. If all three agree, it **confirms** them. If one refuses or does not answer in time, it **cancels** the others.

Each server has its own process and database. The system handles lost replies, slow servers and crashes without overbooking or booking twice.

## Run with Docker

You need Docker with Compose, and Go 1.26 or later for `make up`.

```bash
make up      # build and start five containers
make down    # stop them; the data stays in the volumes
```

Then open <http://localhost:8080>. The web interface is in Persian.

`make up` first copies the Go modules into `vendor/`, so the build does not have to download them. Without Go installed, use `docker compose up --build`, which downloads the modules during the build. Both need the `golang:1.26-alpine` image, which Docker downloads once.

## Run without Docker

You need Go 1.26 or later and make.

```bash
make run     # five local processes; Ctrl+C stops them
```

The databases are created in `data/`. Ports 8080, 8090 and 8101 to 8103 must be free.

## Test

| Command | What it does |
|---|---|
| `make test` | Automated tests with Go's race detector |
| `make scenarios` | Runs nine scenarios against real processes |
| `make bench` | Measures response time and success rate, in under a minute |

The last two start their own copy of the system with temporary databases. They do not touch a running system.

### Scenarios

Each scenario checks the final state and the capacity used on all three servers.

| Scenario | Expected result |
|---|---|
| All three servers succeed | Confirmed |
| Flight, hotel or conference is full (three scenarios) | Cancelled, no capacity used |
| Hotel answers after the deadline | Cancelled, no capacity used |
| Hotel crashes before Cancel, then restarts | Cancelled, no capacity used |
| Reply to Hold is lost | Confirmed, no duplicate booking |
| TPM crashes during Hold | Cancelled after the restart |
| TPM crashes during Confirm | Confirmed after the restart |

## Settings

| Variable | Default | Used by | Meaning |
|---|---|---|---|
| `ATTEMPT_TIMEOUT` | `1500ms` | tpm | Time allowed for one request |
| `HOLD_DEADLINE` | `4s` | tpm | Total time for one Hold, including retries |
| `HOLD_TTL` | `60s` | three servers | How long a temporary hold lasts |
| `SWEEP_INTERVAL` | `5s` | three servers | How often expired holds are released |
| `SEED_CAPACITY` | 20, 15, 50 | three servers | Starting capacity for flight, hotel and conference |
| `DEMO_MODE` | off | ui and three servers | Test page and simulated faults |

Docker Compose and `make run` both turn `DEMO_MODE` on.

## Documents

| Document | Read it to learn |
|---|---|
| [Architecture and design](docs/architecture.md) | How a booking works, how it stays correct, and why it was built this way |
| [API reference](docs/api.md) | Every endpoint, contract and error code |
| [Crash course](docs/crash-course.md) | The ideas of the course, explained with this project |
| [Performance report](docs/performance-report.md) | Response time, success rate and the gain from parallel requests |
| [Demo guide](docs/demo-script.md) | What to show in a live demo or video |
