# Redelivery

Redelivery is a local lab for breaking background jobs on purpose. It reproduces a client that loses the response to a request the receiver may already have recorded, and shows what each side saw.

This archive holds one executable. There is nothing to install, and it runs without other files or a network.

## Start

```sh
./redelivery demo
```

This runs all scenarios and prints a local URL. In the inspector, select **Reveal receiver**, then press **Play**. The receiver and the inspector listen only on `127.0.0.1`. Ctrl-C stops the program and removes its temporary files.

To call it from any directory, move `redelivery` to a directory on your `PATH`.

### Check the download

Compare the archive with the published `SHA256SUMS` file before you unpack it:

```sh
sha256sum --ignore-missing -c SHA256SUMS       # Linux
shasum -a 256 --ignore-missing -c SHA256SUMS   # macOS
```

`./redelivery version` prints the tag it was built from, or the revision if there was no tag.

### macOS

The executable is not notarized. If macOS blocks it because a browser downloaded it, check the archive as above, then remove the download mark:

```sh
xattr -d com.apple.quarantine redelivery
```

## Commands

```sh
./redelivery run close-after-write --trace trace.json   # one scenario, both key policies
./redelivery batch --jobs 1000 --workers 8 --seed 1     # seeded workload on a worker pool
./redelivery batch --jobs 5000 --data ./state           # resumable after an interruption
./redelivery inspect trace.json                         # browse a saved trace offline
./redelivery verify trace.json                          # recompute its summary and print it
```

`./redelivery help` lists the scenarios. `./redelivery batch --help` lists the flags.

In a batch, the first Ctrl-C lets each worker finish its current job. A second one kills the workers. Both keep the results so far. To resume, repeat the command with the same flags. If either policy's data is damaged or belongs to another workload, nothing runs and no record changes. A `--trace` file cannot replace a file that belongs to a data directory.

Exit codes: 0 success, 1 failure, 2 usage error, 130 interrupted. Duplicated entries are a result you may be looking for, so a batch that has them still exits 0.

## Limits

- Everything runs on one host and records only synthetic units.
- Up to 10,000 jobs and 32 workers per batch, 20 attempts per job, and 64 MiB and 500,000 events per trace.
- Scenario times are logical. They show how leases and retries work and say nothing about speed.

Redelivery is available under the [MIT license](LICENSE). Licenses of the included software are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
