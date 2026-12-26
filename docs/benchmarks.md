# Benchmarks

```sh
make bench
```

The command rebuilds the executable, discards one warm-up batch, runs every workload and writes [backend.json](benchmarks/backend.json) and [inspector.json](benchmarks/inspector.json) with every sample and its exact command. It then regenerates the tables on this page. `make check` fails when a table does not match the recorded data.

<!-- generated: machine -->
Apple M4 Pro, 14 logical CPUs, 24 GiB, Darwin 27.3.0,
Go 1.27.5, SQLite 3.54.1. Recorded on 2026-12-26 with redelivery v0.0.0-20261226120911-fb2cb2077d31.
<!-- end -->

Other applications were running. Unless a table says otherwise, a value is the median of 18 batches of 1,000 jobs: seeds 1, 2 and 3, both key policies, three repeats. The lease is 2 seconds.

## Throughput

Jobs per second, median (minimum to maximum):

<!-- generated: throughput -->
| Workers | Fault rate 0 | Fault rate 0.05 | Fault rate 0.2 |
| ---: | ---: | ---: | ---: |
| 1 | 2,278 (1,903 to 2,367) | 374 (351 to 385) | 315 (290 to 328) |
| 2 | 3,266 (2,665 to 3,547) | 411 (386 to 418) | 372 (359 to 379) |
| 4 | 3,253 (1,905 to 3,406) | 426 (397 to 429) | 406 (399 to 412) |
| 8 | 3,277 (2,033 to 3,416) | 426 (403 to 429) | 417 (360 to 421) |
| 16 | 3,056 (2,737 to 3,163) | 420 (368 to 426) | 418 (393 to 422) |
<!-- end -->

The effect of more workers depends on the faults:

- **Without faults**, a second worker helps because one worker spends most of its time waiting for HTTP and for the ledger. Beyond that, workers compete for the single write lock of `queue.db`.
- **With faults**, the lease sets the pace. More workers finish the healthy jobs sooner, but the batch still waits for the leases of killed workers.

## Lock contention

Batches without faults:

<!-- generated: contention -->
| Workers | Claim to ack p50 | Claim to ack p95 | Lock wait per ack p50 | Lock wait per ack p95 | CPU cores busy |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 0.32 ms | 0.39 ms | 0.01 ms | 0.01 ms | 1.3 |
| 2 | 0.35 ms | 0.53 ms | 0.01 ms | 0.08 ms | 2.5 |
| 4 | 0.62 ms | 0.87 ms | 0.20 ms | 0.35 ms | 3.5 |
| 8 | 1.09 ms | 1.53 ms | 0.69 ms | 0.99 ms | 3.1 |
| 16 | 2.21 ms | 3.05 ms | 1.78 ms | 2.36 ms | 3.3 |
<!-- end -->

An acknowledgement makes exactly one attempt to get the lock, so its wait is a clean measure of contention. The wait covers the queue for the write gate and `BEGIN IMMEDIATE`.

`queue_lock_wait_us` in a trace is broader. It adds up every queue write of a worker since its previous queue event. For a `claimed` event that includes claims that another worker won and the search for exhausted jobs. Its sum over all workers can exceed the wall time.

## Where a job spends its time

Time between consecutive recorded events, without faults:

<!-- generated: stages -->
| Step, mean | 1 worker | 8 workers | 16 workers |
| --- | ---: | ---: | ---: |
| claimed to sent | 8 µs | 16 µs | 18 µs |
| sent to received | 136 µs | 150 µs | 164 µs |
| received to recorded | 62 µs | 93 µs | 97 µs |
| recorded to replied | 0 µs | 0 µs | 0 µs |
| replied to responded | 46 µs | 50 µs | 56 µs |
| responded to acknowledged | 75 µs | 804 µs | 1,882 µs |
| settled to claimed | 88 µs | 870 µs | 2,025 µs |
<!-- end -->

Steps that end at the worker include a pipe round trip to the coordinator. `received to recorded` is the write to `ledger.db`. `settled to claimed` is the time from one job's end to the same worker's next claim.

## Cost of durability

<!-- generated: disk -->
| Operation, one process | Time |
| --- | ---: |
| Append one 4 KiB frame to a file and `fsync` | 108 µs (50 µs to 241 µs) |
| Smallest durable SQLite transaction, one page | 83 µs (72 µs to 117 µs) |
| Claim and acknowledge one job, two transactions | 178 µs (146 µs to 304 µs) |
<!-- end -->

Each job needs two durable transactions in `queue.db`, and SQLite runs them one at a time, whatever the number of workers. The table gives the scale of that floor. Single runs vary too much to compare its rows closely. Relaxing `synchronous` would be faster and would give up the durability this lab examines, so it stays `FULL`.

Profile of `BenchmarkClaimAndAcknowledge`:

<!-- generated: profile -->
| CPU samples | Share |
| --- | ---: |
| Commit, everything below included | 63% |
| Writing the WAL | 34% |
| `fsync` on the WAL | 28% |
| Go scheduler, outside the commit | 25% |
<!-- end -->

## Waiting for retries

<!-- generated: retries -->
| Fault rate | Workers | Wall time | Last first attempt ends | Wait after a kill | Wait after a lost response |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0.05 | 1 | 2.67 s | 0.67 s | 2.00 s | 0.32 s |
| 0.05 | 8 | 2.35 s | 0.32 s | 2.00 s | 0.14 s |
| 0.2 | 1 | 3.15 s | 1.16 s | 2.00 s | 0.57 s |
| 0.2 | 8 | 2.40 s | 0.37 s | 2.00 s | 0.17 s |
<!-- end -->

A killed worker cannot release its claim, so the job waits for the rest of the 2 second lease. After a lost response the worker releases the job with a 100 ms delay. The gap between the last first attempt and the wall time is spent waiting for leases, not working.

## Fixed costs

<!-- generated: fixed -->
| Cost | Value |
| --- | ---: |
| Batch start to first claim, 1 worker | 23.0 ms |
| Batch start to first claim, 16 workers | 28.7 ms |
| CPU time while 1 worker waits out a 10 s lease, startup included | 0.25 s in 10.0 s |
| CPU time while 16 workers wait out a 10 s lease, startup included | 2.18 s in 10.1 s |
| Largest process, 6,000 jobs and 8 workers | 70 MiB |
<!-- end -->

The process size is the largest single process, not the sum of all workers.

## Correctness

Each request is compared with the generated workload by ID, entry count and units. Three values belong to seeds 1, 2 and 3. A range means that repeats differed.

<!-- generated: correctness -->
| Workload | Policy | Batches | Retries | Duplicated requests | Missing | Wrong units |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 100 jobs, every first attempt fails, seed 1 | unkeyed | 1 | 100 | 49 | 0 | 0 |
| 100 jobs, every first attempt fails, seed 1 | keyed | 1 | 100 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0, seeds 1 / 2 / 3 | unkeyed | 45 | 0 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0, seeds 1 / 2 / 3 | keyed | 45 | 0 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0.05, seeds 1 / 2 / 3 | unkeyed | 45 | 50 / 53 / 53 | 29 / 24 / 28 | 0 | 0 |
| 1,000 jobs, fault rate 0.05, seeds 1 / 2 / 3 | keyed | 45 | 50 / 53 / 53 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | unkeyed | 45 | 210 / 235 / 192 | 108 / 123 / 112 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | keyed | 45 | 210 / 235 / 192 | 0 | 0 | 0 |
| 2,000 jobs, 32 workers, 100 ms lease, no faults, seed 1 | unkeyed | 3 | 0 | 0 | 0 | 0 |
<!-- end -->

In the last workload no fault is injected. A worker can wait or be descheduled for longer than a 100 ms lease, and then its job runs twice. Zero duplicates there is an observation about one machine, not a guarantee.

## Inspector

<!-- generated: inspector -->
One recorded batch with 54,924 events, Chromium 161.0.8219.4, headless.

| Measure | Samples | p50 | p95 | Max |
| --- | ---: | ---: | ---: | ---: |
| Scrub to a random time, until after the next paint | 300 | 21.1 ms | 23.8 ms | 25.2 ms |
| Open the file from memory, until rendered | 10 | 30.0 ms | not reported | 32.8 ms |

The JavaScript heap measured 33.6 to 33.6 MiB after garbage collection over 10 consecutive loads.
<!-- end -->

Thirty warm-up selections are discarded. The target was a selection p95 under 100 ms. The figure includes waiting for the next frame and uses input events sent from script. Headless Chromium on this machine says little about a slow laptop or a phone.

## Limits

- `synchronous=FULL` calls `fsync`. On macOS that does not force the drive to flush its cache, so Linux results will differ.
- CPU and memory come from `/usr/bin/time`. CPU time covers the coordinator and all workers.
- CI does not enforce speed. It checks correctness.
