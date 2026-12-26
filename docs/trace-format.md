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

Events carry `seq`, `at_us`, `kind`, `job` and `attempt`, and where they apply `worker`, `outcome`, `detail`, `entries` and `lock_wait_us`. `entries` on a receiver event is the number of ledger entries for that request at that point.

| Lane | Kinds |
|---|---|
| Queue | `enqueued`, `claimed`, `lease_expired`, `acknowledged`, `ack_rejected`, `released`, `dead` |
| Worker | `sent`, `responded`, `request_failed`, `paused`, `resumed`, `killed` |
| Receiver | `received`, `recorded`, `deduplicated`, `refused`, `replied`, `connection_closed` |

`lease_expired` appears only in scenarios, where the coordinator controls the clock. In a batch, a second `claimed` event without a `released` event before it shows the expiry.

## Reading

Go and TypeScript readers both reject unknown versions, missing, null or unknown fields, out-of-order events, references to missing jobs, unprintable text and files over the limits. They share the cases in `internal/trace/testdata/cases.json`.

Limits are 64 MiB, 16 runs, 10,000 jobs per run, 500,000 events, 1,000 events per job and 256 characters per text field. Whole numbers must be written without a fraction: Go rejects `1.0`, which JavaScript cannot tell from `1`. The Go reader also recomputes `summary` and rejects a file whose totals do not match. The browser does not, so run `redelivery verify` on a file you did not record.

A matching summary shows that a file is consistent. It does not prove where the file came from.

Traces contain synthetic IDs and amounts. They leave out claim tokens, file paths and port numbers.
