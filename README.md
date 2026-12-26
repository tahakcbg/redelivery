# Redelivery

When a client loses the response to a request, did the server already record it? Redelivery reproduces that situation on your machine and shows both sides.

It runs a SQLite job queue, worker processes and an HTTP receiver with its own SQLite ledger. It breaks them at a chosen point, records every step, and compares what the worker could see with what the receiver stored.

![Two runs with the same client failure. One ledger holds 1 entry, the other holds 2.](docs/images/write-point.png)

## Start

You need Go 1.27.5, Node.js 24 or later, and Make on macOS or Linux.

```sh
make demo
```

This builds one executable, runs all scenarios and prints a local URL. In the inspector:

1. Both workers report `connection closed before a response`. Nothing on the client side tells them apart.
2. Select **Reveal receiver**. Ledger A is empty. Ledger B already holds the entry.
3. Press **Play**. Both workers retry. A ends with 1 entry, B with 2.
4. Under **Compare**, choose *Connection closed after the write*. With a stable key, the same retry leaves 1 entry.

After the build, nothing needs Node.js or a network. The receiver and the inspector listen only on `127.0.0.1`.

## Results

One request should produce one ledger entry.

| Scenario | First attempt | No key | Stable key |
|---|---|---:|---:|
| `none` | finishes | 1 | 1 |
| `crash-before-send` | worker killed before the request | 1 | 1 |
| `close-before-write` | receiver closes the connection, writes nothing | 1 | 1 |
| `close-after-write` | receiver writes, then closes the connection | **2** | 1 |
| `crash-before-ack` | worker killed after the response | **2** | 1 |
| `overlap` | paused worker outlives its lease | **2** | 1 |

A stable key works here because the receiver stores the key and the entry in one transaction. See [delivery semantics](docs/delivery-semantics.md) for what that does not cover.

## Commands

```sh
redelivery run close-after-write --trace trace.json   # one scenario, both key policies
redelivery batch --jobs 1000 --workers 8 --seed 1     # seeded workload on a worker pool
redelivery batch --jobs 5000 --data ./state           # resumable after an interruption
redelivery inspect trace.json                         # browse a saved trace offline
redelivery verify trace.json                          # recompute its summary and print it
```

`make build` puts the executable at `bin/redelivery`. `redelivery help` lists scenarios, and `redelivery batch --help` lists flags.

In a batch, the first Ctrl-C lets each worker finish its current job. A second one kills the workers. Both keep the results so far. In `run`, and while `demo` is still recording, one Ctrl-C stops at once and saves nothing.

To resume a batch, repeat the command with the same `--data` and flags. If the directory is damaged or incomplete, the batch stops, says why and changes no records. A `--trace` file cannot replace a file that belongs to a data directory.

Exit codes: 0 success, 1 failure, 2 usage error, 130 interrupted. A batch with duplicated entries still exits 0, because duplicates are a result and not an error.

In the inspector, the arrow keys step, Space plays, Home and End jump, and R reveals the receiver.

![A batch of 300 requests. The selected request has two ledger entries without a key and one with a stable key.](docs/images/batch.png)

## Limits

- One host. The lab does not model network partitions, clock skew between machines or power loss.
- Scenarios use a logical clock, so their times show lease and retry rules, not speed. Batches use real time.
- A seed fixes request sizes and fault placement. It does not fix OS scheduling. The inspector plays back a recording and does not re-run it.
- The receiver only records synthetic units. Targets, commands and payloads are not configurable.
- Caps: 10,000 jobs and 32 workers per batch, 20 attempts per job, 64 MiB and 500,000 events per trace.
- A resumed batch records only its last session. Use a new `--trace` file to keep the earlier events.

## Documentation

- [Architecture](docs/architecture.md): processes, ownership and transactions
- [Delivery semantics](docs/delivery-semantics.md): failure matrix, assumptions and when keys fail
- [Trace format](docs/trace-format.md)
- [Benchmarks](docs/benchmarks.md): throughput, contention, durability cost and raw results
- [Acceptance matrix](docs/acceptance.md): each behavior and its test
- [Demo script](docs/demo.md): 45 seconds
- [Contributing](CONTRIBUTING.md)

No license has been chosen yet. Dependency licenses are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
