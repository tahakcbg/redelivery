# Architecture

The queue and the ledger cannot commit together. That gap is what the lab studies, so it is a real boundary here: two files, two owners and HTTP between them.

```mermaid
flowchart LR
  subgraph coordinator[Coordinator process]
    receiver[HTTP receiver]
    recorder[Event recorder]
  end
  worker[Worker processes]
  queue[(queue.db)]
  ledger[(ledger.db)]
  trace[Trace JSON]
  inspector[Inspector]

  worker -- "claim, settle" --> queue
  coordinator -- "enqueue, audit" --> queue
  worker -- "POST /usage" --> receiver
  receiver -- "record" --> ledger
  worker -. "report, then wait" .-> recorder
  receiver -. "observe" .-> recorder
  recorder --> trace --> inspector
```

A worker is the same executable, started as a child process. It receives the queue path and the receiver URL. It never receives the ledger path.

## Transactions

| Transaction | File | Contents |
|---|---|---|
| Enqueue | `queue.db` | every job of a workload, or none |
| Claim | `queue.db` | pick a job, record the attempt, set a new token and lease, mark an expired attempt |
| Settle | `queue.db` | check the token and the lease, then acknowledge, release or dead-letter |
| Reap | `queue.db` | dead-letter jobs whose last permitted attempt has outlived its lease |
| Record | `ledger.db` | insert the entry under its unique key, or compare the payload with the original |

No transaction spans both files or stays open during an HTTP request. Both files use WAL with `synchronous=FULL`. Every write starts with `BEGIN IMMEDIATE` and waits up to 5 seconds for the lock. A worker that cannot get the lock exits, and its job returns when the lease expires. A lease is timed from the moment the lock is held, not from when the worker started waiting.

The `attempts` table keeps the worker, times and outcome of every attempt. The programs never read it back. It is there to query with any SQLite client after a `--data` run.

SQLite allows one writer per file. More workers therefore queue for the same lock, as the [benchmarks](benchmarks.md) show. The bundled SQLite must be 3.51.3 or later, which fixes a WAL corruption bug with concurrent connections. A test enforces this.

## Workers and checkpoints

A worker reports each step on stdout and waits for a reply on stdin before it continues. This has three uses:

- The coordinator can kill or pause a worker at an exact step, without sleeps.
- A worker's event is recorded before anything that step causes at the receiver.
- If the coordinator dies, stdin closes and the workers exit.

The cost is one pipe round trip per step, which is included in batch timings.

The receiver records `replied` just before it writes the response. It records `connection_closed` just before it closes the socket.

Workers run in their own process group, so Ctrl-C reaches only the coordinator. It then asks each worker to finish its current job. Workers that miss the deadline are killed, and a second Ctrl-C kills them at once. The coordinator still audits both databases and saves the partial trace. A batch slot replaces a failed worker up to three times before the batch stops with an error. Planned kills do not count.

## Time

Scenarios freeze logical time inside an attempt and advance it exactly to the next lease expiry or retry. Batches use the system clock for leases, so a clock adjustment during a batch can shorten or extend a lease.

## Inspector

The Svelte application is compiled into the executable. Its server only answers `GET` and `HEAD`, has no endpoint that changes state, and rejects any `Host` other than its own loopback address. That blocks DNS rebinding. The content security policy allows only its own assets.

The browser parses the trace once and indexes events by job. Selecting an event reads one job's events. Long lists render only visible rows. Only the overview is downsampled, to 240 buckets. The event log always holds every event.

## Packages

| Package | Responsibility |
|---|---|
| `internal/sqlite` | connection settings, busy errors, transactions |
| `internal/queue` | jobs, leases and attempts |
| `internal/ledger` | entries and unique keys |
| `internal/receiver` | HTTP endpoint and dropped connections |
| `internal/worker` | one attempt: claim, send, settle |
| `internal/lab` | scenarios, the worker pool and audits |
| `internal/trace` | trace schema, limits and summaries |
| `internal/inspector` | embedded assets and local server |
| `internal/cli` | commands and output |
| `web` | inspector source |
