# Trace format

A trace is one JSON document. [examples/demo.json](../examples/demo.json) holds all scenarios.

| Field | Meaning |
|---|---|
| `format`, `version` | `redelivery-trace`, `1` |
| `environment` | tool, Go and SQLite versions, OS and architecture |
| `runs[]` | one run per scenario or batch and key policy |

Each run has:

| Field | Meaning |
|---|---|
| `id` | unique within the document, such as `close-after-write.keyed` or `batch.keyed` |
| `policy` | `unkeyed` or `keyed` |
| `clock` | `logical` for scenarios, `wall` for batches |
| `status` | `complete` or `interrupted` |
| `resumed` | the run continued from a data directory, so `events` cover only the last session and can be empty |
| `workload` | seed, sizes, lease, retry delay and request timeout |
| `wall_us` | real elapsed time |
| `jobs[]` | state and attempts read from `queue.db`, entries and units read from `ledger.db` after the run |
| `events[]` | observations in recorded order |
| `summary` | totals, rates and percentiles derived from `jobs`, `events`, `clock` and `wall_us` |

Events carry `seq`, `at_us`, `kind`, `job` and `attempt`, and where they apply `worker`, `outcome`, `detail`, `entries` and `lock_wait_us`. `entries` on a receiver event is the number of ledger entries for that request at that point. `lock_wait_us` is the time a worker waited to write to `queue.db` since its previous queue event.

| Lane | Kinds |
|---|---|
| Queue | `enqueued`, `claimed`, `lease_expired`, `acknowledged`, `ack_rejected`, `released`, `dead` |
| Worker | `sent`, `responded`, `request_failed`, `paused`, `resumed`, `killed` |
| Receiver | `received`, `recorded`, `deduplicated`, `refused`, `replied`, `connection_closed` |

`lease_expired` appears only in scenarios, where the coordinator controls the clock. In a batch, `ack_rejected`, a second `claimed` event or the lease duration can show that a lease is over, but not exactly when it ended. The inspector draws that stretch dotted.

## Reading

Go and TypeScript readers both reject unknown versions, missing, null or unknown fields, out-of-order events, references to missing jobs, unprintable text and files over the limits. They share the cases in `internal/trace/testdata/cases.json`.

Limits are 64 MiB, 16 runs, 10,000 jobs per run, 500,000 events, 1,000 events per job, 256 characters per text field and 2^53 - 1 for whole numbers. An optional field can be left out, but it cannot be `null`. An empty `events` list is valid.

The Go reader is stricter in four ways. Everything it accepts, the browser accepts too.

- It rejects repeated fields. `JSON.parse` keeps the last one.
- It recomputes `summary` and rejects totals that do not match.
- It rejects whole numbers written as `1.0` or `1e0`. `JSON.parse` hides the difference from the browser.
- It rejects a byte order mark, which the browser removes while decoding the file.

Run `./bin/redelivery verify FILE` on a file you did not record.

A matching summary only shows that a file is consistent. It is no proof of where the file came from.

Traces contain synthetic IDs and amounts. They leave out claim tokens, file paths and port numbers.
