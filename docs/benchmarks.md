# Benchmarks

```sh
make bench
```

The command rebuilds the executable, discards one warm-up batch, runs every workload and regenerates the tables on this page. [backend.json](benchmarks/backend.json) holds the results and the exact command of every batch. [inspector.json](benchmarks/inspector.json) holds every measured interaction. `make check` fails when a table does not match the recorded data.

<!-- generated: machine -->
Apple M4 Pro, 14 logical CPUs, 24 GiB, Darwin 27.3.0,
Go 1.27.5, SQLite 3.54.1. Recorded on 2027-01-01 with redelivery v0.0.0-20270101020224-a4f0624115f1.
<!-- end -->

Other applications were running. Unless a table says otherwise, a value summarizes 18 batches of 1,000 jobs: seeds 1, 2 and 3, both key policies, three repeats. The lease is 2 seconds.

Every median and percentile is a nearest-rank value, so it is always a measured sample: the one at position ⌈n × p⌉ in ascending order. The median of 18 batches is the ninth, the lower of the two middle values. Be careful with a latency such as *claim to ack p95*, which is computed in two steps: first the p95 of the jobs in each batch, then the median of those 18 values. The p95 of all jobs together would be a different number.

## Throughput

Jobs per second, median (minimum to maximum):

<!-- generated: throughput -->
| Workers | Fault rate 0 | Fault rate 0.05 | Fault rate 0.2 |
| ---: | ---: | ---: | ---: |
| 1 | 2,272 (1,695 to 2,595) | 376 (352 to 391) | 331 (312 to 338) |
| 2 | 3,944 (3,281 to 4,101) | 422 (387 to 431) | 378 (348 to 392) |
| 4 | 4,190 (3,361 to 4,581) | 440 (438 to 442) | 420 (362 to 424) |
| 8 | 3,559 (2,959 to 4,268) | 439 (431 to 441) | 431 (412 to 435) |
| 16 | 3,342 (2,303 to 3,894) | 435 (426 to 438) | 430 (423 to 433) |
<!-- end -->

An earlier recording, from 2026-12-26, had a few batches that took up to 7.4 seconds longer than usual. We recorded the comparison below just before it, and all three of its revisions had such batches, including the one without the write gate. That points to the machine rather than the queue, but we did not find the cause. This recording has no such batches.

The effect of more workers depends on the faults:

- Without faults, a second worker helps because one worker spends most of its time waiting for HTTP and for the ledger. Four workers had the highest median here, but from 2 to 8 workers the medians differ by less than repeated batches do. The extra workers wait for the single write lock of `queue.db`, which shows as latency in the next table.
- With faults, a batch takes as long as its leases. More workers finish the healthy jobs sooner, but the batch still waits for the leases of killed workers.

## Lock contention

Batches without faults:

<!-- generated: contention -->
| Workers | Claim to ack p50 | Claim to ack p95 | Lock wait per ack p50 | Lock wait per ack p95 | CPU cores busy |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 0.31 ms | 0.50 ms | 0.01 ms | 0.01 ms | 1.1 |
| 2 | 0.32 ms | 0.53 ms | 0.01 ms | 0.05 ms | 2.2 |
| 4 | 0.50 ms | 0.84 ms | 0.15 ms | 0.35 ms | 3.0 |
| 8 | 0.94 ms | 1.77 ms | 0.56 ms | 1.08 ms | 3.1 |
| 16 | 1.87 ms | 3.42 ms | 1.49 ms | 2.64 ms | 3.2 |
<!-- end -->

An acknowledgement makes exactly one attempt to get the lock, so its wait is a clean measure of contention. The wait covers the queue for the write gate and `BEGIN IMMEDIATE`.

`queue_lock_wait_us` in a trace is broader. It adds up every queue write of a worker since its previous queue event. For a `claimed` event that includes claims that another worker won and the search for exhausted jobs. Its sum over all workers can exceed the wall time.

## Effect of the queue changes

Four changes between the compared revisions affect speed. Writers used to wait inside SQLite, which retries on a timer, and now queue in the kernel, as [Architecture](architecture.md#transactions) describes. Attempts are stored without indexes on their random tokens. SQL statements stay prepared. Idle workers no longer take the write lock to look for work. The table measures all of them together and does not show the share of each. The batches use no key and no faults. Both revisions are older than the worker changes described under [Fixed costs](#fixed-costs).

<!-- generated: comparison -->
Revision bfea4d9 → 88b43aa, median of 15 batches each, recorded on 2026-12-26:

| Workload | Jobs per second | Claim to ack p50 | Claim to ack p95 | Lock wait per ack p50 | Batches with duplicates |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1,000 jobs, 1 worker, 2s lease | 1,856 → 2,201 (+19%) | 0.36 → 0.32 ms (-12%) | 0.51 → 0.43 ms (-16%) | 0.01 → 0.01 ms | 0 → 0 |
| 1,000 jobs, 2 workers, 2s lease | 1,817 → 3,189 (+75%) | 0.36 → 0.36 ms (+1%) | 1.59 → 0.54 ms (-66%) | 0.01 → 0.01 ms | 0 → 0 |
| 1,000 jobs, 4 workers, 2s lease | 1,755 → 3,156 (+80%) | 0.35 → 0.62 ms (+76%) | 3.81 → 0.88 ms (-77%) | 0.01 → 0.20 ms | 1 → 0 |
| 1,000 jobs, 8 workers, 2s lease | 1,547 → 3,169 (+105%) | 0.40 → 1.14 ms (+185%) | 9.47 → 1.62 ms (-83%) | 0.01 → 0.72 ms | 0 → 0 |
| 1,000 jobs, 16 workers, 2s lease | 1,302 → 2,918 (+124%) | 0.49 → 2.29 ms (+363%) | 34.58 → 3.13 ms (-91%) | 0.01 → 1.87 ms | 0 → 0 |
| 1,000 jobs, 32 workers, 2s lease | 1,006 → 2,688 (+167%) | 1.48 → 4.77 ms (+222%) | 81.36 → 8.84 ms (-89%) | 1.03 → 4.29 ms | 1 → 0 |
| 2,000 jobs, 32 workers, 100ms lease | 1,418 → 2,951 (+108%) | 1.50 → 4.80 ms (+221%) | 59.53 → 8.95 ms (-85%) | 0.03 → 4.34 ms | 15 → 2 |
<!-- end -->

Throughput went up and the tail got shorter, but the median got longer. In the older revision with up to 16 workers, at least half of the acknowledgements find the lock free, and the slowest wait through several retries. In the newer one, writers take turns. From 4 workers on, the median job waits longer and the slowest jobs wait far less.

[comparison.json](benchmarks/comparison.json) holds every batch. It also holds an intermediate revision, ce43da9, which already has all four changes.

The raw files name the revisions as they were recorded. Compared with the recorded revisions, their code differs only in the module path, comments and messages. In this repository bfea4d9 is e5ca512, ce43da9 is 761a706 and 88b43aa is 7f1c19e. To repeat the run, build clean checkouts and pass the executables:

```sh
node scripts/compare.mjs comparison.json OLD_EXECUTABLE NEW_EXECUTABLE
```

The script discards one warm-up batch per executable and changes their order in every repeat.

## Where a job spends its time

Time between consecutive recorded events, without faults:

<!-- generated: stages -->
| Step, mean | 1 worker | 8 workers | 16 workers |
| --- | ---: | ---: | ---: |
| claimed to sent | 8 µs | 15 µs | 16 µs |
| sent to received | 128 µs | 168 µs | 184 µs |
| received to recorded | 76 µs | 97 µs | 106 µs |
| recorded to replied | 0 µs | 0 µs | 0 µs |
| replied to responded | 42 µs | 51 µs | 53 µs |
| responded to acknowledged | 76 µs | 700 µs | 1,689 µs |
| settled to claimed | 83 µs | 750 µs | 1,861 µs |
<!-- end -->

Steps that end at the worker include a pipe round trip to the coordinator. `received to recorded` is the write to `ledger.db`. `settled to claimed` is the time from one job's end to the same worker's next claim.

## Cost of durability

<!-- generated: disk -->
| Operation, one process | Time |
| --- | ---: |
| Append one 4 KiB frame to a file and `fsync` | 74 µs (56 µs to 206 µs) |
| Smallest durable SQLite transaction, one page | 104 µs (73 µs to 131 µs) |
| Claim and acknowledge one job, two transactions | 123 µs (109 µs to 154 µs) |
<!-- end -->

Each row is the median (minimum to maximum) of nine runs of a Go benchmark. A job needs two durable transactions in `queue.db`, and SQLite runs them one at a time, whatever the number of workers. Use the table for the rough size of that floor. Single runs vary too much to compare its rows closely. Relaxing `synchronous` would be faster, but it would give up the durability this lab examines, so it stays `FULL`.

Profile of `BenchmarkClaimAndAcknowledge`:

<!-- generated: profile -->
| CPU samples | Share |
| --- | ---: |
| Commit, everything below included | 56% |
| Writing the WAL | 40% |
| `fsync` on the WAL | 15% |
| Go scheduler, outside the commit | 30% |
<!-- end -->

## Waiting for retries

<!-- generated: retries -->
| Fault rate | Workers | Wall time | Last first attempt ends | Wait after a kill | Wait after a lost response |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0.05 | 1 | 2.65 s | 0.65 s | 2.00 s | 0.29 s |
| 0.05 | 8 | 2.28 s | 0.27 s | 2.00 s | 0.11 s |
| 0.2 | 1 | 3.02 s | 1.02 s | 2.00 s | 0.49 s |
| 0.2 | 8 | 2.32 s | 0.31 s | 2.00 s | 0.14 s |
<!-- end -->

A killed worker cannot release its claim, so the job waits for the rest of the 2 second lease. After a lost response the worker releases the job with a 100 ms delay. The gap between the last first attempt and the wall time is spent waiting for leases, not working.

## Fixed costs

<!-- generated: fixed -->
| Cost | Value |
| --- | ---: |
| Batch start to first claim, 1 worker | 25.3 ms |
| Batch start to first claim, 16 workers | 31.4 ms |
| CPU time while 1 worker waits out a 10 s lease, startup included | 0.04 s in 10.0 s |
| CPU time while 16 workers wait out a 10 s lease, startup included | 0.32 s in 10.0 s |
| Largest process, 6,000 jobs and 8 workers | 66 MiB |
<!-- end -->

The rows for CPU time and process size are single batches. The process size is the largest single process, not the sum of all workers.

Waiting used to cost more. In the recording from 2026-12-26, 1 worker used 0.24 s of CPU time over the same lease and 16 workers used 2.05 s. Idle workers polled the queue then. Now they rest until a job is due or the coordinator wakes them, and each worker runs on one scheduler thread.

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

No batch without injected faults had a retry or a duplicate in this recording, but that is not guaranteed. When a worker needs longer than its lease, its job runs twice. A 100 ms lease makes that more likely, and in the slow batches of the earlier recording some jobs outlasted even a 2 second lease. No lease is long enough to rule this out. With a stable key, the same event leaves one entry.

## Inspector

<!-- generated: inspector -->
One recorded batch with 54,924 events, Chromium 161.0.8219.4, headless.

| Measure | Samples | p50 | p95 | Max |
| --- | ---: | ---: | ---: | ---: |
| Sequential scrub, until after the next paint | 300 | 20.8 ms | 23.3 ms | 27.5 ms |
| Random access, until after the next paint | 300 | 20.8 ms | 23.0 ms | 24.0 ms |
| Open the file from memory, until rendered | 10 | 30.2 ms | not reported | 33.8 ms |

The JavaScript heap measured 37.8 to 37.8 MiB after garbage collection over 10 consecutive loads.
<!-- end -->

Both selection workloads visit the same 300 evenly spaced times, from the start of the run to its end. The sequential scrub goes through them in order. Random access goes through them in a shuffled order with a fixed seed, so it jumps a third of the run on average. The sequential scrub runs first, and each workload discards 30 warm-up selections. The raw file holds the shuffled positions and every sample in order. The target was a selection p95 under 100 ms. The figure includes waiting for the next frame and uses input events sent from script. Headless Chromium on this machine says little about a slow laptop or a phone.

## Limits

- `synchronous=FULL` calls `fsync`. On macOS that does not force the drive to flush its cache, so Linux results will differ.
- CPU and memory come from `/usr/bin/time`. CPU time covers the coordinator and all workers.
- CI does not enforce speed. It checks correctness.
