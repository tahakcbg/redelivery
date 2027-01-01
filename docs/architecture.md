# Architecture

The queue and the ledger cannot commit together, and that gap is what this lab is for. So the boundary between them is real here: each has its own file and its own owner, and they talk over HTTP.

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

No transaction spans both files or stays open during an HTTP request. Both files use WAL with `synchronous=FULL`. Every write starts with `BEGIN IMMEDIATE` and waits for the lock. A worker that cannot get the lock exits, and its job returns when the lease expires. A lease is timed from the moment the lock is held, not from when the worker started waiting.

Writers of `queue.db` first take an advisory lock on `queue.db-gate`. The kernel wakes the next writer as soon as the lock is free. SQLite on its own retries after sleeping for 1 ms or more, which is longer than most writes take. The gate only decides who waits where. SQLite still takes its own lock, so a missing or ignored gate costs speed, not correctness. Within one process only one operation at a time touches the gate, because the kernel cannot tell the threads of a process apart. A writer that gives up leaves its wait to end on its own and cannot open the gate for anyone else. A writer waits up to 5 seconds for the gate and up to 5 seconds for SQLite. Idle workers only read the queue. They tell the coordinator when its next job is due, and it holds its reply until then, until a retry is scheduled or until no job is left. It never holds it for more than a second.

The `attempts` table keeps the worker, times and outcome of every attempt. Workers never read it back. A resume uses it to check the state of each job, and any SQLite client can query it after a `--data` run.

SQLite allows one writer per file. More workers therefore queue for the same lock, as the [benchmarks](benchmarks.md) show. The bundled SQLite must be 3.51.3 or later, which fixes a WAL corruption bug with concurrent connections. A test enforces this.

## Workers and checkpoints

A worker reports each step on stdout and waits for a reply on stdin before it continues. This has three uses:

- The coordinator can kill or pause a worker at an exact step, without sleeps.
- A worker's event is recorded before anything that step causes at the receiver.
- If the coordinator dies, stdin closes and the workers exit.

Each step costs one pipe round trip, which is included in batch timings.

The receiver records `replied` just before it writes the response. It records `connection_closed` just before it closes the socket.

Workers run in their own process group, so Ctrl-C reaches only the coordinator. It then asks each worker to finish its current job. Workers that miss the deadline are killed, and a second Ctrl-C kills them at once. The coordinator still audits both databases and saves the partial trace. A batch slot replaces a failed worker up to three times before the batch stops with an error. Planned kills do not count.

## Data directory

`--data DIR` keeps one directory per key policy. A batch locks every existing directory before it checks any database, locks a new one as it creates it, and holds each lock until the run for that policy ends. The locks are taken in a fixed order and never waited for, so two batches cannot block each other: the second one stops at once. This can also happen for a moment after a batch was killed. Repeat the command then.

| State | Contents | On the next run |
|---|---|---|
| new | nothing, or an empty `workload.json` | is prepared |
| preparing | `workload.json` with `"preparing": true` | is checked, then finished |
| ready | `workload.json`, `queue.db` and `ledger.db` | is checked, then resumed |

The record is written to a draft, synced and renamed. It becomes ready only after every job is committed to `queue.db`. From then on, databases are opened but never created.

No worker starts until every selected policy has passed these checks:

- Both files pass SQLite's integrity and foreign key checks.
- `queue.db` holds exactly the workload of this command, with its attempt limit.
- Each job's attempts are numbered without gaps, none follows an attempt that ended the job, and the last one agrees with the job's state and due time.
- Each entry in `ledger.db` belongs to a job, has its units, and has the job's key or no key, as the policy requires.
- No job has more entries than attempts, and no acknowledged job lacks one.

A workspace in *preparing* may hold no jobs or all of them, but no attempt and no ledger entry, because no worker has started yet. Every existing workspace is checked before anything is written to any of them.

If a check fails, the batch stops, names the problem and repairs nothing. No record changes, but opening a database after a crash lets SQLite move changes it had already committed from its log into the main file. The checks cannot detect an edit that leaves both files consistent.

After the checks, each workspace is written on its own. A write error, such as a full disk, can leave one prepared and another not. Repeating the command finishes both.

The two directories share no transaction. With `--policy both`, the unkeyed run finishes before the keyed one starts. An interruption between them leaves the first directory finished and the second in its *preparing* state, and repeating the command continues from there. If the second run fails, the results of the first are still printed and saved.

State must be regular files inside the directory. Symbolic links and files with a second hard link are refused. `--trace` cannot replace state under any path, even in a directory that is only partly prepared.

## Time

Scenarios freeze logical time inside an attempt and advance it exactly to the next lease expiry or retry. Batches use the system clock for leases, so a clock adjustment during a batch can shorten or extend a lease.

## Inspector

The Svelte application is compiled into the executable. Its server only answers `GET` and `HEAD`, has no endpoint that changes state, and rejects any `Host` other than its own loopback address. That blocks DNS rebinding. The content security policy allows only its own assets.

The browser parses the trace once and indexes events by job. Selecting an event reads one job's events. Long lists render only visible rows. Only the overview is downsampled, to 240 buckets. The event log lists every event of the selected job, or of the whole run under *All jobs*. While the receiver is hidden, the comparisons of two write points use neutral titles and leave receiver steps out of the log, because their number would tell the runs apart.

## Packages

| Package | Responsibility |
|---|---|
| `internal/sqlite` | connection settings, busy errors, transactions |
| `internal/queue` | jobs, leases, attempts and the write gate |
| `internal/ledger` | entries and unique keys |
| `internal/receiver` | HTTP endpoint and dropped connections |
| `internal/worker` | one attempt: claim, send, settle |
| `internal/lab` | scenarios, the worker pool, data directories and audits |
| `internal/trace` | trace schema, limits and summaries |
| `internal/inspector` | embedded assets and local server |
| `internal/cli` | commands and output |
| `web` | inspector source |
