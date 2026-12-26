import { execFileSync, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { cpus, platform, release, tmpdir, totalmem } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const binary = join(root, 'bin/redelivery');
const output = process.argv[2];
if (!output) throw new Error('usage: node scripts/bench.mjs OUTPUT.json');

const REPEATS = 3;
const SEEDS = [1, 2, 3];
const CRASHING_SEED = 4;
const directory = mkdtempSync(join(tmpdir(), 'redelivery-bench-'));
const trace = join(directory, 'trace.json');

const total = (values) => values.reduce((sum, value) => sum + value, 0);
const quantile = (values, rank) =>
  values.toSorted((a, b) => a - b)[Math.max(0, Math.ceil(values.length * rank) - 1)] ?? 0;

function measuredBatch(args) {
  const mac = platform() === 'darwin';
  const timed = spawnSync('/usr/bin/time', [mac ? '-l' : '-v', binary, ...args, '--trace', trace], {
    encoding: 'utf8',
  });
  if (timed.status !== 0) throw new Error(`${args.join(' ')} failed: ${timed.stderr}`);
  const read = (pattern) => {
    const match = timed.stderr.match(pattern);
    if (!match) throw new Error(`/usr/bin/time did not report ${pattern}`);
    return Number(match[1]);
  };
  return {
    ...JSON.parse(readFileSync(trace, 'utf8')),
    cpu_s: mac
      ? read(/([\d.]+) user/) + read(/([\d.]+) sys/)
      : read(/User time \(seconds\): ([\d.]+)/) + read(/System time \(seconds\): ([\d.]+)/),
    peak_process_mib: mac
      ? read(/(\d+)\s+maximum resident set size/) / 2 ** 20
      : read(/Maximum resident set size \(kbytes\): (\d+)/) / 2 ** 10,
  };
}

function stages(events) {
  const previous = { job: new Map(), worker: new Map() };
  const durations = {};
  const retryWaits = { killed: [], released: [] };
  let lastFirstAttempt = 0;
  for (const event of events) {
    if (event.kind === 'enqueued') continue;
    const before = previous.job.get(event.job);
    const idleSince = previous.worker.get(event.worker);
    if (event.kind === 'claimed') {
      if (idleSince !== undefined)
        (durations['settled to claimed'] ??= []).push(event.at_us - idleSince);
      if (before && before.kind in retryWaits)
        retryWaits[before.kind].push(event.at_us - before.at_us);
    } else if (before) {
      (durations[`${before.kind} to ${event.kind}`] ??= []).push(event.at_us - before.at_us);
    }
    if (event.attempt === 1) lastFirstAttempt = event.at_us;
    previous.job.set(event.job, event);
    if (event.worker) previous.worker.set(event.worker, event.at_us);
  }
  const settling = events
    .filter(({ kind }) => kind === 'acknowledged')
    .map((event) => event.lock_wait_us ?? 0);
  return {
    first_claim_us: events.find(({ kind }) => kind === 'claimed').at_us,
    last_first_attempt_us: lastFirstAttempt,
    acknowledge_lock_wait_p50_us: quantile(settling, 0.5),
    acknowledge_lock_wait_p95_us: quantile(settling, 0.95),
    retry_wait_after_kill_p50_us: quantile(retryWaits.killed, 0.5),
    retry_wait_after_release_p50_us: quantile(retryWaits.released, 0.5),
    stage_mean_us: Object.fromEntries(
      Object.entries(durations)
        .filter(([, values]) => values.length >= 100)
        .map(([name, values]) => [name, Math.round(total(values) / values.length)]),
    ),
  };
}

function sample({ jobs, workers, seed, faultRate, policy, lease = '2s' }) {
  const args = ['batch', '--jobs', jobs, '--workers', workers, '--seed', seed];
  args.push('--fault-rate', faultRate, '--lease', lease, '--policy', policy);
  const { environment, runs, cpu_s, peak_process_mib } = measuredBatch(args.map(String));
  const [run] = runs;
  return {
    environment,
    result: {
      command: `redelivery ${args.join(' ')}`,
      policy,
      status: run.status,
      wall_us: run.wall_us,
      cpu_s: Number(cpu_s.toFixed(2)),
      peak_process_mib: Number(peak_process_mib.toFixed(1)),
      ...run.summary,
      ...stages(run.events),
    },
  };
}

function goBenchmarks() {
  const run = (path, ...flags) =>
    execFileSync('go', ['test', path, '-run', '^$', '-bench', '.', ...flags], {
      cwd: root,
      encoding: 'utf8',
    });
  const results = {};
  const text = Array.from(
    { length: 9 },
    () => run('./internal/sqlite') + run('./internal/queue'),
  ).join('');
  for (const [, name, nanoseconds] of text.matchAll(
    /^Benchmark(\w+?)(?:-\d+)?\s+\d+\s+([\d.]+) ns\/op/gm,
  )) {
    (results[name] ??= []).push(Number(nanoseconds));
  }
  const profile = join(directory, 'cpu.prof');
  const program = join(directory, 'queue.test');
  run('./internal/queue', '-benchtime', '5s', '-cpuprofile', profile, '-o', program);
  const top = execFileSync(
    'go',
    ['tool', 'pprof', '-top', '-cum', '-nodecount', '2000', program, profile],
    {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    },
  );
  const share = (symbol) => {
    const line = top
      .split('\n')
      .find((row) => row.trim().replace(' (inline)', '').endsWith(` ${symbol}`));
    return line && Number(line.trim().split(/\s+/)[4].replace('%', ''));
  };
  const shares = {
    commit: share('database/sql.(*Tx).Commit'),
    write_wal: share('modernc.org/libc.Xpwrite') ?? share('modernc.org/libc.Xpwrite64'),
    sync_wal: share('modernc.org/libc.Xfsync') ?? share('modernc.org/libc.Xfdatasync'),
    go_scheduler: share('runtime.schedule'),
  };
  const missing = Object.keys(shares).filter((name) => shares[name] === undefined);
  if (missing.length > 0) throw new Error(`profile has no samples for ${missing.join(', ')}`);
  return { nanoseconds: results, claim_and_acknowledge_cpu_percent: shares };
}

const workloads = [];
for (const faultRate of [0, 0.05, 0.2]) {
  for (let repeat = 0; repeat < REPEATS; repeat++) {
    for (const workers of [1, 2, 4, 8, 16]) {
      for (const seed of SEEDS) {
        for (const policy of ['unkeyed', 'keyed']) {
          workloads.push({ jobs: 1000, workers, seed, faultRate, policy });
        }
      }
    }
  }
}
for (const policy of ['unkeyed', 'keyed']) {
  workloads.push({ jobs: 100, workers: 4, seed: 1, faultRate: 1, policy });
}
workloads.push({
  jobs: 6000,
  workers: 8,
  seed: 1,
  faultRate: 0,
  policy: 'unkeyed',
});
for (let repeat = 0; repeat < REPEATS; repeat++) {
  workloads.push({
    jobs: 2000,
    workers: 32,
    seed: 1,
    faultRate: 0,
    policy: 'unkeyed',
    lease: '100ms',
  });
}
for (const workers of [1, 16]) {
  workloads.push({
    jobs: 1,
    workers,
    seed: CRASHING_SEED,
    faultRate: 1,
    policy: 'keyed',
    lease: '10s',
  });
}

try {
  const { environment } = sample({
    jobs: 200,
    workers: 8,
    seed: 1,
    faultRate: 0,
    policy: 'keyed',
  });
  const samples = workloads.map((workload) => ({
    workload,
    ...sample(workload).result,
  }));
  const machine = {
    cpu: cpus()[0].model,
    logical_cpus: cpus().length,
    memory_gib: totalmem() / 2 ** 30,
    kernel: release(),
  };
  const result = {
    recorded_at: new Date().toISOString(),
    environment,
    machine,
    go: goBenchmarks(),
    samples,
  };
  writeFileSync(output, `${JSON.stringify(result, null, 1)}\n`);
} finally {
  rmSync(directory, { recursive: true });
}
