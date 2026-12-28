# Distributed systems crash course

This guide reviews the main ideas of the course and shows where each one appears in this project. You do not need to read the code first.

**Sources.** "Book" is *Distributed Systems* by van Steen and Tanenbaum, 4th edition, with printed page numbers. "Slides 1, p. 64" means page 64 of `slides.01.pdf`. The text says so when something comes from elsewhere.

| Section | Question |
|---|---|
| [1. The big picture](#1-the-big-picture) | What is a distributed system, and why is it hard? |
| [2. Design goals](#2-design-goals) | What makes a system good? |
| [3. Architecture](#3-architecture) | How are the parts arranged? |
| [4. Processes and threads](#4-processes-and-threads) | How is work done at the same time? |
| [5. Communication and failure](#5-communication-and-failure) | What do we do when no reply comes? |
| [6. Coordination, time and names](#6-coordination-time-and-names) | How do we order events and protect shared resources? |
| [7. Distributed transactions](#7-distributed-transactions) | How do we do everything or nothing? |
| [8. Consistency and CAP](#8-consistency-and-cap) | What do we give up when the network fails? |
| [9. Recovery](#9-recovery) | How do we continue after a crash? |
| [10. The road ahead](#10-the-road-ahead) | How would this project grow into a real system? |
| [11. Exam questions](#11-exam-questions) | Quick review |

## 1. The big picture

A distributed system is a set of networked computers whose processes and resources are spread **sufficiently** across several machines. When they are spread because they **have to be**, for example because different organisations own them, the book calls the system decentralised (Book pp. 4-5).

The main difference from an ordinary program is **partial failure**: one part breaks while the rest keeps running (Book p. 18).

**In this project:** you can stop the hotel server and the other parts still run. In real life the airline, the hotel and the conference organiser would be three separate companies, so spreading the system would not be optional.

### Eight false assumptions

Many systems become fragile because their designers believed one of these (Book p. 53; Slides 1, p. 78).

| False assumption | What this project does |
|---|---|
| The network is reliable | Uses deadlines, retries and operations that are safe to repeat |
| Latency is zero | Sends the three requests in parallel |
| The topology does not change | Reads server addresses from settings, using service names |
| The network is homogeneous | Uses JSON over HTTP as a common format |
| The network is secure | **Not handled.** Traffic is not encrypted |
| Bandwidth is infinite | Messages are small, but nothing limits them |
| Transport cost is zero | Not considered |
| There is one administrator | Each server has its own data and rules, but one person runs them all |

## 2. Design goals

### Transparency

Transparency means hiding from the user that the system is distributed (Book p. 12; Slides 1, p. 17).

| Type | What it hides | In this project |
|---|---|---|
| Access | Different ways to reach data | The user sees a single form |
| Location | Where a resource is | The user never sees server addresses |
| Concurrency | That others use the same resource | Other bookings cannot corrupt the capacity |
| Failure | Failures and recovery | Partly: retries are automatic, but a failed booking is shown |

Full transparency is not always a good idea (Slides 1, pp. 18-22). This project deliberately shows the status of each server, because users need to know which booking failed.

### Dependability

- **Availability:** is the system ready right now?
- **Reliability:** does it keep running for a long time without interruption?

These are different. A system that stops for one millisecond every hour is highly available but not reliable (Book p. 19).

A **fault** is the cause, an **error** is the wrong state it creates, and a **failure** is when the system cannot do what it promised. Fault tolerance means the service continues even though faults occur (Book pp. 19-20).

### Scalability

A system can grow in size, in geography and in administration (Book pp. 24-25). The main techniques are hiding delays, splitting the work and making copies (Slides 1, pp. 48-51).

**In this project:** parallel requests hide delay. When all three servers are equally slow, three parallel Holds take about a third of the time of three Holds in a row. See the [performance report](performance-report.md).

## 3. Architecture

![How the parts communicate](images/communication.svg)

| Idea | In this project | Source |
|---|---|---|
| Multitiered architecture | Browser, user interface, TPM, and servers with databases | Book p. 80; Slides 2, p. 27 |
| Client and server at the same time | The TPM is a server for the interface and a client of the three servers | Slides 2, p. 28 |
| REST | Each reservation is a resource at `/v1/reservations/{txID}` | Slides 2, p. 10 |
| Middleware | The TPM coordinates the transaction, so the application does not have to | Book p. 40; Slides 1, p. 64 |

### Coupling

With direct communication, both sides must be running at the same time and must know each other. With events, the sender does not need to know the receiver (Slides 2, p. 17). This project communicates directly. That is simpler, but if the hotel is down, the booking fails.

### Is a central part always bad?

No. The book calls this a common misconception and separates a **logically** central design from a **physically** central one. DNS is logically central but runs on a very large number of machines (Book p. 6; Slides 1, p. 10).

Our TPM is central in both ways. The cure is not to remove the coordinator but to replicate it. See [Is the TPM a single point of failure?](architecture.md#is-the-tpm-a-single-point-of-failure)

## 4. Processes and threads

**Threads** let a program do other work while it waits for the network (Slides 3, p. 7). User level threads are cheap, while kernel threads are scheduled by the operating system. A combined approach runs user threads on top of kernel threads (Slides 3, pp. 15-17).

**In this project:** Go's goroutines use this combined approach. The assignment asks for three independent threads, so each Hold is tied to a real operating system thread with `runtime.LockOSThread`. The transaction page shows the three thread numbers.

**Containers** separate processes using namespaces, a layered file system and control groups (Slides 3, p. 31). The five parts of this project run in five containers.

**Stateless and stateful servers.** A stateless server keeps no information about its clients. *Soft state* is information kept only for a limited time (Book p. 152). Our servers are stateful, because they store reservations on disk. A hold is similar to soft state in one way: it ends by itself after 60 seconds.

## 5. Communication and failure

### When no reply comes

Suppose the TPM asks the hotel to hold a room and gets no reply before the deadline. One of three things may have happened:

![Three reasons why a reply may not arrive](images/timeout-ambiguity.svg)

The TPM cannot tell these cases apart. In case 1 no room is held. In cases 2 and 3 the hotel really has set a room aside.

If the TPM simply gave up, that room would stay blocked for no reason. So it does two things:

1. **Try again with the same ID.** If the room is already held, the hotel returns the existing reservation and does not hold a second room.
2. **Cancel if there is still no clear answer.** If a room was held, this releases it.

### Five things that can go wrong in a remote call

From Book pp. 509-514:

| Failure | What this project does |
|---|---|
| The server cannot be found | Retries until the deadline. Nothing was sent, so no Cancel is needed |
| The request is lost | Sends it again |
| The server crashes after receiving the request | Sends it again. A saved reservation is still in the database |
| The reply is lost | Sends the request again. The server returns the same reservation |
| The client crashes (here, the TPM) | Recovers from its log, and holds expire by themselves |

### Can something happen exactly once?

- **At least once:** repeat until a reply arrives. The work may be done several times.
- **At most once:** never repeat. The work may not be done at all.
- **Exactly once:** what we want, but it cannot be guaranteed in general (Book pp. 511-512).

The practical answer is "at least once" with **idempotent** operations, which can be repeated without extra effect (Book p. 513). Here, the transaction ID is the primary key of the reservation table. However many times a Hold arrives, there is only one reservation.

### Types of failure

From Book pp. 467-468:

| Type | Meaning | How this project tests it |
|---|---|---|
| Crash | The server stops | Kill the hotel or the TPM |
| Omission | A message is not received or not sent | Drop the reply after saving the reservation |
| Timing | The reply comes too late | Delay the reply past the deadline |
| Arbitrary (Byzantine) | The server gives wrong or dishonest answers | Not handled; the servers are trusted |

## 6. Coordination, time and names

**Time.** Clocks on different computers never agree perfectly. Lamport showed that the order of events often matters more than the exact time. A message is always sent before it is received. Two events with no such link between them are called **concurrent** (Book pp. 260-261).

**In this project:** only the TPM records the events of a transaction, using its own clock, so the servers' clocks do not need to agree. Each server also uses its own clock to decide when a hold expires. The three Holds have no fixed order among themselves, but all of them finish before the decision.

**Mutual exclusion.** In the centralised algorithm, one coordinator grants access to a resource (Book p. 273). Each of our servers is the only guard of its own capacity. It checks and reduces capacity in one database transaction, so two people cannot take the last seat.

**Names.** The transaction ID is random and says nothing about location, which the book calls a flat name (Book p. 329). All servers use this ID to refer to the same transaction.

## 7. Distributed transactions

This is the heart of the project. The book itself uses a trip with three flights as its example of a nested transaction, and describes the TP monitor as the part that coordinates it (Book pp. 39-40).

The **distributed commit** problem is: either every member performs the operation, or none does (Book p. 528).

### Two phase commit (2PC)

The coordinator first collects votes and then announces the decision (Book p. 529). Our project has a very similar shape:

| 2PC | This project |
|---|---|
| vote-request | Hold |
| vote-commit | The reply HELD |
| vote-abort | A refusal, such as no capacity |
| Decision written to the log | `CONFIRMING` or `CANCELLING` is saved |
| global-commit | Confirm |
| global-abort | Cancel |

![Steps of a successful booking](images/sequence-success.svg)

### So what is different?

In 2PC, a participant that has voted yes **may not decide alone**. If the coordinator crashes while everyone is ready, everyone waits. This is why 2PC is called a **blocking** protocol (Book pp. 530-531).

In our project a hold has a time limit. After 60 seconds the server releases the capacity by itself.

| | 2PC | This project |
|---|---|---|
| Coordinator is down for a long time | Participants stay blocked | Capacity is released automatically |
| Price | Waiting and locked resources | A confirmed booking may have to be cancelled later |

**This is the most important design choice in the project:** servers never block, and in return we accept that some work may have to be undone. Three phase commit also avoids blocking, but it is rarely used in practice (Book p. 534).

### Saga

The book does not cover sagas. Garcia-Molina and Salem introduced them in 1987. A long transaction is split into short local ones, and each has a **compensating action** that undoes it. The book does describe the need for this: if a subtransaction commits and its parent then aborts, the subtransaction must still be undone (Book p. 39).

This project is a saga with a coordinator. See [Architecture and design](architecture.md#transaction-pattern-orchestrated-saga).

## 8. Consistency and CAP

**Eventual consistency.** The book defines this for copies of the same data: if nothing changes for a while, all copies become equal (Book p. 407). Our servers do not hold copies of the same data, but they behave in a similar way. For a moment the flight may be confirmed while the hotel is not. Normally, all three soon reach the same result.

**The CAP theorem** is about shared, replicated data. When the network splits, a system cannot offer both full consistency and full availability (Book pp. 505-506). The practical lesson for us is that we must choose what happens when a server cannot be reached:

- Accept a trip without a confirmed hotel: **available, but wrong**.
- Refuse the booking until the hotel is back: **correct, but not available**.

This project chooses to be correct. Asking someone to try again is better than selling the same seat twice.

## 9. Recovery

- **Backward recovery** returns to an earlier correct state.
- **Forward recovery** moves on to a new correct state (Book p. 536).

This project borrows from both ideas. The TPM saves every decision to disk before sending a command. After a restart it reads the last saved state:

| Last saved state | What the TPM does |
|---|---|
| `CREATED` or `HOLDING` | Nothing was promised yet, so it cancels |
| `CONFIRMING` | The decision was made, so it continues to confirm |
| `CANCELLING` | It continues to cancel |

A 2PC coordinator must also save its decision, so that it can send it again after a crash (Book p. 531).

**The general rule:** save first, then act. The other way round, you would not know after a crash what you had promised.

## 10. The road ahead

None of the steps below is built. The table shows how each next problem leads to another part of the course.

| Step | Problem | Solution | Course topic |
|---|---|---|---|
| 1 | Booking stops when the TPM fails | Several TPMs with a replicated log and an elected leader | Consensus and Raft (Book pp. 289, 475) |
| 2 | One TPM cannot handle heavy load | Split transactions between TPMs by ID | Partitioning (Slides 1, p. 50) |
| 3 | Servers must be running at the same time | A persistent message queue between the TPM and the servers | Message oriented communication (Book p. 220) |
| 4 | Showing capacity to many users is slow | Read copies and caching | Replication and consistency (Book p. 391) |
| 5 | Anyone who can reach a server can send it commands | Encryption and authentication between services | Security (Book p. 545) |
| 6 | Finding the cause of an error across services is hard | Distributed tracing with the transaction ID | Not in these sources |

Every step adds complexity. Being distributed is not a goal in itself (Book p. 53), so take a step only when you really have the problem it solves.

## 11. Exam questions

**Is it still a distributed system if there is a central TPM?**
Yes. Processes and data are spread over five independent parts. The TPM is a single point of failure for availability, but that does not make the system any less distributed.

**Why is a timeout not treated as a definite failure?**
The request may have succeeded and only the reply was lost. From a distance, a slow server looks the same as a crashed one (Book p. 504).

**What happens if Cancel arrives before Hold?**
The server remembers the ID as cancelled and refuses the Hold when it arrives.

**Why not use 2PC?**
If the coordinator fails, participants may stay blocked. Independent companies should not have to lock their resources because someone else's system is down.

**Do you guarantee exactly once?**
Not exactly once delivery. A request may arrive several times, but because operations are idempotent, its **effect** happens only once.

**Do you have isolation, as in ACID?**
Within each server, yes. Across the whole trip, not completely: others may see reduced capacity for a while, but Hold stops them from taking the same seat.

**What if a hold has expired by the time of Confirm?**
That server refuses, and the TPM cancels all three bookings, including any already confirmed.

**What is the weakest point of the design?**
Permanently losing `tpm.db` during Confirm, because the information needed for automatic repair is lost with it.
