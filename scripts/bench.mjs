import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { cpus, release, tmpdir, totalmem } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const binary = join(root, 'bin/redelivery');
const output = process.argv[2];
if (!output) throw new Error('usage: node scripts/bench.mjs OUTPUT.json');

const REPEATS = 3;
const directory = mkdtempSync(join(tmpdir(), 'redelivery-bench-'));

function measure({ jobs, workers, seed, faultRate }) {
  const trace = join(directory, 'trace.json');
  const args = ['batch', '--jobs', jobs, '--workers', workers, '--seed', seed];
  const command = [...args, '--fault-rate', faultRate].map(String);
  execFileSync(binary, [...command, '--trace', trace], { stdio: 'ignore' });
  const { environment, runs } = JSON.parse(readFileSync(trace, 'utf8'));
  return {
    environment,
    samples: runs.map(({ policy, wall_us, status, summary }) => ({
      command: `redelivery ${command.join(' ')}`,
      policy,
      status,
      wall_us,
      ...summary,
    })),
  };
}

const workloads = [{ jobs: 100, workers: 4, seed: 1, faultRate: 1 }];
for (const faultRate of [0, 0.2]) {
  for (const workers of [1, 8]) {
    for (const seed of [1, 2, 3]) {
      for (let repeat = 0; repeat < REPEATS; repeat++) {
        workloads.push({ jobs: 1000, workers, seed, faultRate });
      }
    }
  }
}

try {
  const { environment } = measure({ jobs: 200, workers: 8, seed: 1, faultRate: 0 });
  const samples = workloads.flatMap((workload) => measure(workload).samples);
  const machine = {
    cpu: cpus()[0].model,
    logical_cpus: cpus().length,
    memory_gib: totalmem() / 2 ** 30,
    kernel: release(),
  };
  const result = { recorded_at: new Date().toISOString(), environment, machine, samples };
  writeFileSync(output, `${JSON.stringify(result, null, 1)}\n`);
} finally {
  rmSync(directory, { recursive: true });
}
