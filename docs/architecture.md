# Architecture and design

One booking needs three independent servers to agree. This page explains how the parts work together, what happens when one fails, and why the system was built this way.

**In short:** the TPM holds a place on all three servers in parallel, saves its decision, then confirms or cancels all three. Every command can be repeated safely, and every hold expires by itself.

## Parts of the system

![How the parts communicate](images/communication.svg)

A two way arrow means a request and its reply. The part higher up always starts the conversation.

There is one exception, which the picture leaves out. When `DEMO_MODE` is on, the test page contacts the three servers directly to show capacity and simulate faults. Bookings always go through the TPM.

| Part | Job | Code |
|---|---|---|
| User interface | Takes the request, shows the status of each booking and the final result | `internal/ui` |
| Transaction Processing Monitor (TPM) | Creates the ID, runs three threads, enforces deadlines, decides, compensates and logs events | `internal/tpm` |
| Flight server | Seats per route and date | `internal/flight` |
| Hotel server | Rooms per city and night | `internal/hotel` |
| Conference server | Tickets per conference | `internal/conference` |

Each part is a separate process in its own container. The three servers share a code library for the protocol (`internal/participant`), but each has its own process, database, tables and capacity rules. There is no shared database, and no server knows that the others exist.

## How a booking works

Time runs from top to bottom. Solid lines are requests and dashed lines are replies. The three requests in each phase are sent at the same time; they are drawn one below the other only to keep the picture readable.

### When everything succeeds

![Steps of a successful booking](images/sequence-success.svg)

### When the conference is full

![Steps of a failed booking](images/sequence-failure.svg)

## Transaction pattern: orchestrated saga

| Step | Role in the saga | Meaning |
|---|---|---|
| Hold on all three servers, in parallel | Compensatable | Can be undone with Cancel |
| TPM saves `CONFIRMING` | Pivot | The decision to go ahead |
| Confirm on all three servers, in parallel | Retriable | Repeated until the server answers |

**Why not a simple saga?** In a simple saga each server books immediately and undoes the booking if another one fails. Other users could see a booking that later disappears. Here, Hold sets capacity aside without making the booking final. The assignment also requires Hold, Confirm and Cancel.

**How does this relate to TCC?** Hold, Confirm and Cancel are the Try, Confirm and Cancel of the TCC pattern. TCC can be seen as a saga with temporary reservations.

**Why not two phase commit (2PC)?** In 2PC, a server that has voted yes must wait for the coordinator, even if the coordinator has crashed. Here every operation is a short local transaction, and a hold expires by itself.

**What does this cost?** The three servers do not change at exactly the same moment. For a short time one may be confirmed while another is not. The interface reports success only when all three are confirmed.

## Transaction states

![States of a transaction](images/states.svg)

## Server API

All three servers offer the same operations: Hold, Confirm, Cancel, and reading a reservation or the capacity. The [API reference](api.md) lists every endpoint, body and error code, and shows [what each command does in each state](api.md#what-each-command-does-in-each-state).

## How the system stays correct

1. **No duplicate bookings.** The transaction ID is the primary key on every server. Repeating Hold, Confirm or Cancel has no extra effect.
2. **No reply does not mean failure.** If a request may have reached a server, the TPM sends Cancel even without a reply. If no connection was ever made, there is nothing to cancel.
3. **A late Hold has no effect.** When Cancel arrives for an unknown ID, the server remembers that ID as cancelled and refuses any later Hold for it.
4. **Save first, then act.** The TPM stores each decision in its database before sending the command.
5. **Recovery after a crash.** On restart, the TPM cancels transactions that had no decision yet and finishes the ones that did.
6. **No forgotten holds.** Each server releases expired holds itself, even if the TPM is down.
7. **No overbooking.** Checking and reducing capacity happen in one `BEGIN IMMEDIATE` transaction. A `CHECK` rule in the table is a second safeguard.
8. **Double clicks are safe.** Each form has a unique key, so submitting it twice returns the same transaction.

## Threads and deadlines

Every transaction starts three goroutines. Each one is tied to its own operating system thread with `runtime.LockOSThread`. All three wait until everyone is ready and then start together. The thread numbers are logged and shown on the transaction page.

The threads never wait for each other. Each has its own 4 second deadline, and a single attempt may take at most 1.5 seconds. Only the coordinator waits for the results.

## Technology choices

| Choice | Reason |
|---|---|
| Go | Concurrency is part of the language, `context` makes deadlines simple, and each service is one executable file |
| REST with JSON | Needs only Go's standard library, is easy to test with curl, and PUT suits a Hold that can be repeated safely |
| Goroutines tied to threads | Gives the three independent threads the assignment asks for, with simple code |
| SQLite | A separate file with real transactions for each server, and no database server to run |
| templ and HTMX | Pages are written in Go and update live without handwritten JavaScript |
| Docker | Runs each server separately and makes it easy to show a real server failure |

## Is the TPM a single point of failure?

Yes, for **availability**. While the TPM is down, nobody can book. A temporary crash does not break **consistency**, because its decisions are already saved.

The system is still distributed. Five processes communicate only over the network, each server owns its data, and each can fail on its own. Two phase commit and orchestrated sagas both use a coordinator, and the assignment requires a TPM.

| When the TPM crashes | What happens |
|---|---|
| New bookings | Not possible until it is back |
| Transactions without a decision | Cancelled after the restart |
| Transactions with a saved decision | Continued after the restart |
| Temporary holds | Expire on the servers after 60 seconds |
| Overbooking | Cannot happen, because each server controls its own capacity |

If the TPM is down for longer than the hold time during Confirm, one server may no longer be able to confirm. The TPM then cancels all three bookings when it returns, including any that were already confirmed.

`make scenarios` includes a TPM crash during Hold and another during Confirm.

### Remaining risk

If `tpm.db` is permanently lost during Confirm, one server may have confirmed while another hold expires. The information needed to repair this automatically is then gone.

### How to remove it

1. **Several TPMs with a replicated log.** The log is kept in a replicated database, and a lease makes sure only one TPM works on a transaction at a time. If one fails, another continues.
2. **A saga without a coordinator (choreography).** The services react to each other's events. This does not fit the assignment, which requires a TPM, and the message broker would then need replication instead.

Simply starting a second TPM would not work: the log is a local SQLite file, and recovery assumes there is only one TPM. The assignment does not ask for high availability, so the simpler design was chosen.

## Limitations

- There is one TPM, as explained above.
- If a server stays down after Hold, its transaction stays in "cancelling" or "confirming" until the server returns.
- There is no login, payment or encryption between services. These are outside the scope of the assignment.
