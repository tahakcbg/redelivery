# Benchmarks

```sh
make bench
```

The command rebuilds the executable, discards one warm-up batch, runs every workload and writes [backend.json](benchmarks/backend.json) and [inspector.json](benchmarks/inspector.json). The backend file holds every sample with its exact command.

Reference machine: Apple M4 Pro, 14 logical CPUs, 24 GiB, macOS 27.3, Go 1.27.5, SQLite 3.54.1. Other applications were running. Recorded on 2026-12-26.

## Backend

Nine samples per row: seeds 1, 2 and 3, three repeats each, 1,000 jobs per sample. Values are minimum / median / maximum.

| Workers | Fault rate | Policy | Jobs per second | Claim to ack p95 | Total queue lock wait |
|---:|---:|---|---:|---:|---:|
| 1 | 0 | unkeyed | 1915 / 2067 / 2096 | 0.41 / 0.43 / 0.47 ms | 10 / 10 / 12 ms |
| 1 | 0 | keyed | 1840 / 2048 / 2118 | 0.41 / 0.44 / 0.48 ms | 10 / 10 / 13 ms |
| 8 | 0 | unkeyed | 1684 / 1784 / 1943 | 8.62 / 8.80 / 9.34 ms | 2.57 / 3.25 / 3.42 s |
| 8 | 0 | keyed | 1602 / 1691 / 1884 | 8.77 / 8.93 / 18.60 ms | 3.08 / 3.25 / 3.41 s |
| 1 | 0.2 | unkeyed | 309 / 322 / 326 | 2.00 s | 29 / 30 / 32 ms |
| 1 | 0.2 | keyed | 292 / 320 / 325 | 2.00 s | 29 / 30 / 32 ms |
| 8 | 0.2 | unkeyed | 370 / 374 / 380 | 2.00 s | 6.49 / 6.84 / 7.15 s |
| 8 | 0.2 | keyed | 365 / 374 / 376 | 2.00 s | 6.88 / 7.00 / 7.27 s |

Lock wait is summed over all workers, so it can exceed the wall time.

**More workers do not raise throughput.** Every claim and acknowledgement needs the single write lock of `queue.db`. Eight workers mostly wait for it. In a CPU profile of `BenchmarkClaimAndAcknowledge`, WAL writes took 47% of samples and `fsync` 11%. Relaxing `synchronous` would be faster and would give up the durability this lab examines, so it stays `FULL`.

**With faults, the lease sets the pace.** A killed worker's job waits 2 seconds for its lease. That wait dominates both wall time and p95.

### Memory and idle cost

Measured once by hand, outside `make bench`:

- `/usr/bin/time -l redelivery batch --jobs 6000 --workers 8 --policy unkeyed --trace FILE` reported a maximum resident set of 78.7 MB. That is the largest single process, not the sum of all workers.
- `redelivery inspect examples/demo.json` held 15 MiB and used no measurable CPU time (`ps`, 10 ms resolution) over 20 seconds with its page open.

### Correctness

Each request is compared with the generated workload by ID, entry count and units.

| Workload | Policy | Retries | Duplicated requests | Missing | Wrong units |
|---|---|---:|---:|---:|---:|
| 100 jobs, every first attempt fails, seed 1 | unkeyed | 100 | 49 | 0 | 0 |
| 100 jobs, every first attempt fails, seed 1 | keyed | 100 | 0 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | unkeyed | 210 / 235 / 192 | 108 / 123 / 112 | 0 | 0 |
| 1,000 jobs, fault rate 0.2, seeds 1 / 2 / 3 | keyed | 210 / 235 / 192 | 0 | 0 | 0 |

Counts were the same at 1 and 8 workers and in every repeat. That is an observation, not a guarantee. A worker can wait longer for the lock than its lease lasts. With 32 workers and a 100 ms lease, 2,000 jobs without injected faults produced 59 stale results and 59 duplicated requests in one unkeyed run.

## Inspector

One recorded batch with 54,924 events, headless Chromium 161 at 1440 by 900, production build. Thirty warm-up selections are discarded.

| Measure | Samples | p50 | p95 | Max |
|---|---:|---:|---:|---:|
| Scrub to a random time, until after the next paint | 300 | 22.0 ms | 25.4 ms | 26.4 ms |
| Open the file, about 6.4 MB, from memory, until rendered | 10 | 29.9 ms | not reported | 32.7 ms |

The target was a selection p95 under 100 ms. The JavaScript heap measured 38.3 MiB after garbage collection on each of 10 consecutive loads.

The selection figure includes waiting for the next frame and uses input events sent from script. Headless Chromium on this machine says little about a slow laptop or a phone.

## Limits

- `synchronous=FULL` calls `fsync`. On macOS that does not force the drive to flush its cache, so Linux results will differ.
- Timings include one pipe round trip per recorded step.
- CI does not enforce speed. It checks correctness.
