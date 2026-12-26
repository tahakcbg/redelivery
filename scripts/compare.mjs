import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { cpus, release, tmpdir } from 'node:os';
import { join } from 'node:path';

const [output, ...binaries] = process.argv.slice(2);
if (!output || binaries.length < 2)
  throw new Error('usage: node scripts/compare.mjs OUTPUT.json BINARY BINARY...');

const REPEATS = 15;
const WORKLOADS = [
  ...[1, 2, 4, 8, 16, 32].map((workers) => ({ jobs: 1000, workers, lease: '2s' })),
  { jobs: 2000, workers: 32, lease: '100ms' },
];
const directory = mkdtempSync(join(tmpdir(), 'redelivery-compare-'));
const trace = join(directory, 'trace.json');

function sample(binary, { jobs, workers, lease }, seed) {
  const args = ['batch', '--jobs', jobs, '--workers', workers, '--seed', seed];
  args.push('--fault-rate', 0, '--lease', lease, '--policy', 'unkeyed');
  execFileSync(binary, [...args.map(String), '--trace', trace], { stdio: 'ignore' });
  const { environment, runs } = JSON.parse(readFileSync(trace, 'utf8'));
  const [{ status, wall_us, summary, events }] = runs;
  const waits = events
    .filter(({ kind }) => kind === 'acknowledged')
    .map((event) => event.lock_wait_us ?? 0)
    .toSorted((a, b) => a - b);
  const rank = (share) => waits[Math.max(0, Math.ceil(waits.length * share) - 1)];
  return {
    revision: environment.tool,
    command: `redelivery ${args.join(' ')}`,
    status,
    wall_us,
    ...summary,
    acknowledge_lock_wait_p50_us: rank(0.5),
    acknowledge_lock_wait_p95_us: rank(0.95),
  };
}

try {
  for (const binary of binaries) sample(binary, WORKLOADS[0], 1);
  const samples = [];
  for (let repeat = 0; repeat < REPEATS; repeat++) {
    for (const workload of WORKLOADS) {
      for (let turn = 0; turn < binaries.length; turn++) {
        const binary = binaries[(repeat + turn) % binaries.length];
        samples.push({ workload, repeat, turn, ...sample(binary, workload, (repeat % 3) + 1) });
      }
    }
  }
  const revisions = samples.slice(0, binaries.length).map(({ revision }) => revision);
  const result = {
    recorded_at: new Date().toISOString(),
    machine: { cpu: cpus()[0].model, logical_cpus: cpus().length, kernel: release() },
    revisions,
    samples,
  };
  writeFileSync(output, `${JSON.stringify(result, null, 1)}\n`);
} finally {
  rmSync(directory, { recursive: true });
}
