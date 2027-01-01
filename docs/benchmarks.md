# Benchmarks

```sh
make bench
```

The command rebuilds the executable, discards one warm-up batch, runs every workload and regenerates the tables on this page. [backend.json](benchmarks/backend.json) holds the results and the exact command of every batch. [inspector.json](benchmarks/inspector.json) holds every measured interaction. `make check` fails when a table does not match the recorded data.

<!-- generated: machine -->
Apple M4 Pro, 14 logical CPUs, 24 GiB, Darwin 27.3.0,
Go 1.27.5, SQLite 3.54.1. Recorded on 2026-12-26 with redelivery v0.0.0-20261226225048-88b43aaa1542.
<!-- end -->

Other applications were running. Unless a table says otherwise, a value summarizes 18 batches of 1,000 jobs: seeds 1, 2 and 3, both key policies, three repeats. The lease is 2 seconds.

Every median and percentile is a nearest-rank value, so it is always a measured sample: the one at position ⌈n × p⌉ in ascending order. The median of 18 batches is the ninth, the lower of the two middle values. Be careful with a latency such as *claim to ack p95*, which is computed in two steps: first the p95 of the jobs in each batch, then the median of those 18 values. The p95 of all jobs together would be a different number.

## Throughput

Jobs per second, median (minimum to maximum):

<!-- generated: throughput -->
| Workers | Fault rate 0 | Fault rate 0.05 | Fault rate 0.2 |
| ---: | ---: | ---: | ---: |
| 1 | 2,160 (479 to 2,528) | 375 (341 to 388) | 321 (288 to 329) |
| 2 | 3,177 (187 to 3,379) | 412 (292 to 417) | 373 (340 to 380) |
| 4 | 3,176 (1,764 to 3,329) | 426 (425 to 428) | 408 (403 to 411) |
| 8 | 3,151 (130 to 3,315) | 427 (424 to 429) | 418 (415 to 422) |
| 16 | 2,866 (181 to 2,994) | 423 (385 to 426) | 418 (416 to 421) |
<!-- end -->

The low minimums come from a few batches that took up to 7.4 seconds longer than usual. We recorded the comparison below just before, and all three of its revisions had such batches, including the one without the write gate. That points to the machine rather than the queue, but we did not find the cause. The samples are kept, and the medians hardly depend on them.

The effect of more workers depends on the faults:

- Without faults, a second worker helps because one worker spends most of its time waiting for HTTP and for the ledger. From 2 to 8 workers, throughput is flat: the medians differ by less than repeated batches do. The extra workers wait for the single write lock of `queue.db`, which shows as latency in the next table.
- With faults, a batch takes as long as its leases. More workers finish the healthy jobs sooner, but the batch still waits for the leases of killed workers.

## Lock contention

Batches without faults:

<!-- generated: contention -->
| Workers | Claim to ack p50 | Claim to ack p95 | Lock wait per ack p50 | Lock wait per ack p95 | CPU cores busy |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 0.32 ms | 0.44 ms | 0.01 ms | 0.01 ms | 1.3 |
| 2 | 0.36 ms | 0.53 ms | 0.01 ms | 0.07 ms | 2.5 |
| 4 | 0.63 ms | 0.86 ms | 0.21 ms | 0.37 ms | 3.3 |
| 8 | 1.14 ms | 1.56 ms | 0.73 ms | 1.04 ms | 3.1 |
| 16 | 2.31 ms | 3.29 ms | 1.88 ms | 2.55 ms | 3.2 |
<!-- end -->

An acknowledgement makes exactly one attempt to get the lock, so its wait is a clean measure of contention. The wait covers the queue for the write gate and `BEGIN IMMEDIATE`.

`queue_lock_wait_us` in a trace is broader. It adds up every queue write of a worker since its previous queue event. For a `claimed` event that includes claims that another worker won and the search for exhausted jobs. Its sum over all workers can exceed the wall time.

## Effect of the queue changes

Four changes between the compared revisions affect speed. Writers used to wait inside SQLite, which retries on a timer, and now queue in the kernel, as [Architecture](architecture.md#transactions) describes. Attempts are stored without indexes on their random tokens. SQL statements stay prepared. Idle workers no longer take the write lock to look for work. The table measures all of them together and does not show the share of each. The batches use no key and no faults.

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
| claimed to sent | 8 µs | 17 µs | 18 µs |
| sent to received | 144 µs | 143 µs | 180 µs |
| received to recorded | 63 µs | 96 µs | 103 µs |
| recorded to replied | 0 µs | 0 µs | 0 µs |
| replied to responded | 48 µs | 49 µs | 60 µs |
| responded to acknowledged | 78 µs | 851 µs | 1,995 µs |
| settled to claimed | 90 µs | 914 µs | 2,116 µs |
<!-- end -->

Steps that end at the worker include a pipe round trip to the coordinator. `received to recorded` is the write to `ledger.db`. `settled to claimed` is the time from one job's end to the same worker's next claim.

## Cost of durability

<!-- generated: disk -->
| Operation, one process | Time |
| --- | ---: |
| Append one 4 KiB frame to a file and `fsync` | 90 µs (64 µs to 154 µs) |
| Smallest durable SQLite transaction, one page | 73 µs (39 µs to 85 µs) |
| Claim and acknowledge one job, two transactions | 178 µs (118 µs to 213 µs) |
<!-- end -->

Each row is the median (minimum to maximum) of nine runs of a Go benchmark. A job needs two durable transactions in `queue.db`, and SQLite runs them one at a time, whatever the number of workers. Use the table for the rough size of that floor. Single runs vary too much to compare its rows closely. Relaxing `synchronous` would be faster, but it would give up the durability this lab examines, so it stays `FULL`.

Profile of `BenchmarkClaimAndAcknowledge`:

<!-- generated: profile -->
| CPU samples | Share |
| --- | ---: |
| Commit, everything below included | 63% |
| Writing the WAL | 35% |
| `fsync` on the WAL | 27% |
| Go scheduler, outside the commit | 26% |
<!-- end -->

## Waiting for retries

<!-- generated: retries -->
| Fault rate | Workers | Wall time | Last first attempt ends | Wait after a kill | Wait after a lost response |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0.05 | 1 | 2.67 s | 0.67 s | 2.00 s | 0.31 s |
| 0.05 | 8 | 2.34 s | 0.31 s | 2.00 s | 0.13 s |
| 0.2 | 1 | 3.12 s | 1.12 s | 2.00 s | 0.56 s |
| 0.2 | 8 | 2.38 s | 0.36 s | 2.00 s | 0.16 s |
<!-- end -->

A killed worker cannot release its claim, so the job waits for the rest of the 2 second lease. After a lost response the worker releases the job with a 100 ms delay. The gap between the last first attempt and the wall time is spent waiting for leases, not working.

## Fixed costs

<!-- generated: fixed -->
| Cost | Value |
| --- | ---: |
| Batch start to first claim, 1 worker | 28.4 ms |
| Batch start to first claim, 16 workers | 33.0 ms |
| CPU time while 1 worker waits out a 10 s lease, startup included | 0.24 s in 10.0 s |
| CPU time while 16 workers wait out a 10 s lease, startup included | 2.05 s in 10.1 s |
| Largest process, 6,000 jobs and 8 workers | 74 MiB |
<!-- end -->

The rows for CPU time and process size are single batches. The process size is the largest single process, not the sum of all workers.

## Correctness

Each request is compared with the generated workload by ID, entry count and units. Three values belong to seeds 1, 2 and 3. A range means that repeats differed.

<!-- generated: correctness -->
| Workload | Policy | Batches | Retries | Duplicated requests | Missing | Wrong units |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 100 jobs, every first attempt fails, seed 1 | unkeyed | 1 | 100 | 49 | 0 | 0 |
| 100 jobs, every first attempt fails, seed 1 | keyed | 1 | 100 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0, seeds 1 / 2 / 3 | unkeyed | 45 | 0 / 0 to 5 / 0 to 8 | 0 / 0 to 5 / 0 to 8 | 0 | 0 |
| 1,000 jobs, fault rate 0, seeds 1 / 2 / 3 | keyed | 45 | 0 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0.05, seeds 1 / 2 / 3 | unkeyed | 45 | 50 / 53 / 53 | 29 / 24 / 28 | 0 | 0 |
| 1,000 jobs, fault rate 0.05, seeds 1 / 2 / 3 | keyed | 45 | 50 / 53 / 53 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | unkeyed | 45 | 210 / 235 / 192 | 108 / 123 / 112 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | keyed | 45 | 210 / 235 / 192 | 0 | 0 | 0 |
| 2,000 jobs, 32 workers, 100 ms lease, no faults, seed 1 | unkeyed | 3 | 0 to 16 | 0 to 16 | 0 | 0 |
<!-- end -->

Some batches without injected faults still have retries and duplicates. When a worker needs longer than its lease, its job runs twice. A 100 ms lease makes that likely, and in the slow batches described above some jobs outlasted even a 2 second lease. No lease is long enough to rule this out. With a stable key, the same event leaves one entry.

## Inspector

<!-- generated: inspector -->
One recorded batch with 54,924 events, Chromium 161.0.8219.4, headless.

| Measure | Samples | p50 | p95 | Max |
| --- | ---: | ---: | ---: | ---: |
| Sequential scrub, until after the next paint | 300 | 20.6 ms | 23.6 ms | 26.4 ms |
| Random access, until after the next paint | 300 | 20.6 ms | 23.5 ms | 25.8 ms |
| Open the file from memory, until rendered | 10 | 30.0 ms | not reported | 32.7 ms |

The JavaScript heap measured 32.8 to 32.8 MiB after garbage collection over 10 consecutive loads.
<!-- end -->

Both selection workloads visit the same 300 evenly spaced times, from the start of the run to its end. The sequential scrub goes through them in order. Random access goes through them in a shuffled order with a fixed seed, so it jumps a third of the run on average. The sequential scrub runs first, and each workload discards 30 warm-up selections. The raw file holds the shuffled positions and every sample in order. The target was a selection p95 under 100 ms. The figure includes waiting for the next frame and uses input events sent from script. Headless Chromium on this machine says little about a slow laptop or a phone.

## Limits

- `synchronous=FULL` calls `fsync`. On macOS that does not force the drive to flush its cache, so Linux results will differ.
- CPU and memory come from `/usr/bin/time`. CPU time covers the coordinator and all workers.
- CI does not enforce speed. It checks correctness.
