# Redelivery

Redelivery is a local lab for breaking background jobs on purpose. You can watch a worker retry a request that the receiver has already committed, and see how an idempotency key changes what happens next.

When a connection closes before the response arrives, the client cannot tell whether the server recorded the request. If it retries, one charge can become two. If it gives up, the charge may be lost. Redelivery reproduces this on one machine with a SQLite job queue, worker processes and an HTTP receiver that has its own SQLite ledger. It breaks them at a chosen point and records what each side saw.

![Two runs with the same client failure. One ledger holds 1 entry, the other holds 2.](docs/images/write-point.png)

The inspector puts two recorded runs side by side. At first it shows only what the workers could observe, and you reveal what the receiver stored when you are ready. In the picture, both workers saw the same error and both retried. Run A needed that retry. In run B it wrote a second entry.

A stable key makes the retry safe in both cases, because the receiver stores the key and the entry in one transaction. That still isn't exactly-once execution. The queue and the ledger cannot commit together, a job can run out of attempts before any request is sent, and a key protects only what the receiver commits with it. [Delivery semantics](docs/delivery-semantics.md) goes through where each guarantee ends.

## Start

You need Go 1.27.5, Node.js 24 or later, and Make on macOS or Linux.

```sh
make demo
```

This builds one executable, runs all scenarios and prints a local URL. In the inspector:

1. Both workers report `connection closed before a response`. Nothing on the client side tells them apart.
2. Select **Reveal receiver**. In A the connection closed before the write, so the ledger is empty. In B it closed after the write, and the entry is already there.
3. Press **Play**. Both workers retry. A ends with 1 entry, B with 2.
4. Under **Compare**, choose *Connection closed after the write*. Playback starts at the failure again, so press **Play** once more and let it run to the end. Without a key the ledger holds 2 entries. With a stable key it holds 1.

Once it is built, you can run it without Node.js or a network. The receiver and the inspector listen only on `127.0.0.1`.

## Results

Each scenario sends one request, which should produce one ledger entry. This is how many it leaves:

| Scenario | First attempt | No key | Stable key |
|---|---|---:|---:|
| `none` | finishes | 1 | 1 |
| `crash-before-send` | worker killed before the request | 1 | 1 |
| `close-before-write` | receiver closes the connection, writes nothing | 1 | 1 |
| `close-after-write` | receiver writes, then closes the connection | **2** | 1 |
| `crash-before-ack` | worker killed after the response | **2** | 1 |
| `overlap` | paused worker outlives its lease | **2** | 1 |

## Commands

`make build` puts the executable at `bin/redelivery`. Use it rather than `go install`, which leaves out the inspector because its compiled assets are not in the repository.

```sh
./bin/redelivery run close-after-write --trace trace.json   # one scenario, both key policies
./bin/redelivery batch --jobs 1000 --workers 8 --seed 1     # seeded workload on a worker pool
./bin/redelivery batch --jobs 5000 --data ./state           # resumable after an interruption
./bin/redelivery inspect trace.json                         # browse a saved trace offline
./bin/redelivery verify trace.json                          # recompute its summary and print it
```

`./bin/redelivery help` lists scenarios, and `./bin/redelivery batch --help` lists flags.

In a batch, the first Ctrl-C lets each worker finish its current job. A second one kills the workers. Both keep the results so far. In `run`, and while `demo` is still recording, one Ctrl-C stops at once and saves nothing.

To resume a batch, repeat the command with the same `--data` and flags. Every selected policy is checked before any worker starts. If one is damaged, has lost a database or holds another workload, the batch stops, says why and changes no records. A `--trace` file cannot replace a file that belongs to a data directory.

Exit codes: 0 success, 1 failure, 2 usage error, 130 interrupted. Duplicated entries are a result you may be looking for, so a batch that has them still exits 0.

`./bin/redelivery inspect` without a file opens an empty inspector that can load a trace or the included demo. With a trace open, the arrow keys step, Space plays, Home and End jump, and R reveals the receiver.

![A batch of 300 requests. The selected request has two ledger entries without a key and one with a stable key.](docs/images/batch.png)

## Limits

- One host. The lab does not model network partitions, clock skew between machines or power loss.
- Scenarios use a logical clock. Their times show how leases and retries work and say nothing about speed. Batches use real time.
- A seed fixes request sizes and fault placement, but OS scheduling still varies. The inspector plays back a recording and does not re-run it.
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

Redelivery is available under the [MIT license](LICENSE). Dependency licenses are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
