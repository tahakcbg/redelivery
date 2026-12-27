import { readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const docs = fileURLToPath(new URL('../docs/', import.meta.url));
const page = `${docs}benchmarks.md`;
const read = (name) => JSON.parse(readFileSync(`${docs}benchmarks/${name}.json`, 'utf8'));
const backend = read('backend');
const inspector = read('inspector');
const comparison = read('comparison');

const sorted = (values) => values.toSorted((a, b) => a - b);
const quantile = (values, rank) => sorted(values)[Math.max(0, Math.ceil(values.length * rank) - 1)];
const median = (values) => quantile(values, 0.5);
const pick = (criteria) =>
  backend.samples.filter(({ workload }) =>
    Object.entries(criteria).every(([name, value]) => workload[name] === value),
  );
const only = (criteria) => {
  const found = pick(criteria);
  if (found.length !== 1)
    throw new Error(`${found.length} samples match ${JSON.stringify(criteria)}`);
  return found[0];
};
const middle = (samples, field) => median(samples.map((sample) => sample[field]));
const milliseconds = (us, digits = 2) => (us / 1000).toFixed(digits);
const whole = (value) => Math.round(value).toLocaleString('en-US');
const spread = (values, format) =>
  `${format(median(values))} (${format(Math.min(...values))} to ${format(Math.max(...values))})`;
const table = (alignment, header, rows) =>
  [header, [...alignment].map((side) => (side === 'l' ? '---' : '---:')), ...rows]
    .map((cells) => `| ${cells.join(' | ')} |`)
    .join('\n');

const change = (values, format, unit = '') => {
  const [before, after] = values;
  const percent = Math.round((after / before - 1) * 100);
  return `${format(before)} → ${format(after)}${unit} (${percent > 0 ? '+' : ''}${percent}%)`;
};

const WORKERS = [1, 2, 4, 8, 16];
const RATES = [0, 0.05, 0.2];
const grid = (workers, faultRate) => pick({ jobs: 1000, workers, faultRate });

const tables = {
  machine() {
    const { machine, environment, recorded_at } = backend;
    const system = environment.os === 'darwin' ? 'Darwin' : 'Linux';
    return [
      `${machine.cpu}, ${machine.logical_cpus} logical CPUs, ${machine.memory_gib} GiB, ${system} ${machine.kernel},`,
      `Go ${environment.go.replace('go', '')}, SQLite ${environment.sqlite}. Recorded on ${recorded_at.slice(0, 10)} with ${environment.tool}.`,
    ].join('\n');
  },
  throughput: () =>
    table(
      'rrrr',
      ['Workers', ...RATES.map((rate) => `Fault rate ${rate}`)],
      WORKERS.map((workers) => [
        workers,
        ...RATES.map((rate) =>
          spread(
            grid(workers, rate).map((sample) => sample.jobs_per_second),
            whole,
          ),
        ),
      ]),
    ),
  contention: () =>
    table(
      'rrrrrr',
      [
        'Workers',
        'Claim to ack p50',
        'Claim to ack p95',
        'Lock wait per ack p50',
        'Lock wait per ack p95',
        'CPU cores busy',
      ],
      WORKERS.map((workers) => {
        const samples = grid(workers, 0);
        return [
          workers,
          ...[
            'latency_p50_us',
            'latency_p95_us',
            'acknowledge_lock_wait_p50_us',
            'acknowledge_lock_wait_p95_us',
          ].map((field) => `${milliseconds(middle(samples, field))} ms`),
          median(samples.map((sample) => (sample.cpu_s * 1e6) / sample.wall_us)).toFixed(1),
        ];
      }),
    ),
  stages() {
    const counts = [1, 8, 16];
    const groups = counts.map((workers) => grid(workers, 0));
    return table(
      'lrrr',
      ['Step, mean', ...counts.map((workers) => `${workers} worker${workers > 1 ? 's' : ''}`)],
      Object.keys(groups[0][0].stage_mean_us).map((stage) => [
        stage,
        ...groups.map(
          (samples) => `${whole(median(samples.map((sample) => sample.stage_mean_us[stage])))} µs`,
        ),
      ]),
    );
  },
  disk() {
    const names = {
      AppendAndSync: 'Append one 4 KiB frame to a file and `fsync`',
      SmallestDurableWrite: 'Smallest durable SQLite transaction, one page',
      ClaimAndAcknowledge: 'Claim and acknowledge one job, two transactions',
    };
    return table(
      'lr',
      ['Operation, one process', 'Time'],
      Object.entries(names).map(([name, label]) => [
        label,
        spread(backend.go.nanoseconds[name], (value) => `${whole(value / 1000)} µs`),
      ]),
    );
  },
  profile() {
    const names = {
      commit: 'Commit, everything below included',
      write_wal: 'Writing the WAL',
      sync_wal: '`fsync` on the WAL',
      go_scheduler: 'Go scheduler, outside the commit',
    };
    return table(
      'lr',
      ['CPU samples', 'Share'],
      Object.entries(names).map(([name, label]) => [
        label,
        `${Math.round(backend.go.claim_and_acknowledge_cpu_percent[name])}%`,
      ]),
    );
  },
  retries: () =>
    table(
      'rrrrrr',
      [
        'Fault rate',
        'Workers',
        'Wall time',
        'Last first attempt ends',
        'Wait after a kill',
        'Wait after a lost response',
      ],
      RATES.slice(1).flatMap((rate) =>
        [1, 8].map((workers) => {
          const samples = grid(workers, rate);
          return [
            rate,
            workers,
            ...[
              'wall_us',
              'last_first_attempt_us',
              'retry_wait_after_kill_p50_us',
              'retry_wait_after_release_p50_us',
            ].map((field) => `${(middle(samples, field) / 1e6).toFixed(2)} s`),
          ];
        }),
      ),
    ),
  fixed() {
    const idle = (workers) => only({ jobs: 1, workers });
    const large = only({ jobs: 6000 });
    return table(
      'lr',
      ['Cost', 'Value'],
      [
        ...[1, 16].map((workers) => [
          `Batch start to first claim, ${workers} worker${workers > 1 ? 's' : ''}`,
          `${milliseconds(middle(grid(workers, 0), 'first_claim_us'), 1)} ms`,
        ]),
        ...[1, 16].map((workers) => {
          const { cpu_s, wall_us } = idle(workers);
          return [
            `CPU time while ${workers} worker${workers > 1 ? 's wait' : ' waits'} out a 10 s lease, startup included`,
            `${cpu_s.toFixed(2)} s in ${(wall_us / 1e6).toFixed(1)} s`,
          ];
        }),
        ['Largest process, 6,000 jobs and 8 workers', `${large.peak_process_mib.toFixed(0)} MiB`],
      ],
    );
  },
  correctness() {
    const seeds = [1, 2, 3];
    const groups = [
      ['100 jobs, every first attempt fails, seed 1', { jobs: 100 }, [1]],
      ...RATES.map((faultRate) => [
        `1,000 jobs, fault rate ${faultRate}, seeds 1 / 2 / 3`,
        { jobs: 1000, faultRate },
        seeds,
      ]),
      ['2,000 jobs, 32 workers, 100 ms lease, no faults, seed 1', { jobs: 2000 }, [1]],
    ];
    const counts = (samples, field) => {
      const values = sorted([...new Set(samples.map((sample) => sample[field]))]);
      return values.length === 1 ? String(values[0]) : `${values[0]} to ${values.at(-1)}`;
    };
    return table(
      'llrrrrr',
      ['Workload', 'Policy', 'Batches', 'Retries', 'Duplicated requests', 'Missing', 'Wrong units'],
      groups.flatMap(([label, criteria, choices]) =>
        ['unkeyed', 'keyed'].flatMap((policy) => {
          const samples = pick({ ...criteria, policy });
          if (samples.length === 0) return [];
          return [
            [
              label,
              policy,
              samples.length,
              ...['retries', 'duplicated_jobs', 'missing_jobs', 'wrong_unit_jobs'].map((field) => {
                const cells = choices.map((seed) =>
                  counts(pick({ ...criteria, policy, seed }), field),
                );
                return new Set(cells).size === 1 ? cells[0] : cells.join(' / ');
              }),
            ],
          ];
        }),
      ),
    );
  },
  comparison() {
    const { revisions, samples } = comparison;
    const compared = [revisions[0], revisions.at(-1)];
    const workloads = [...new Set(samples.map(({ workload }) => JSON.stringify(workload)))];
    const short = (revision) => revision.slice(revision.lastIndexOf('-') + 1).slice(0, 7);
    const repeats = samples.filter(
      ({ revision, workload }) =>
        revision === revisions[0] && JSON.stringify(workload) === workloads[0],
    ).length;
    return [
      `Revision ${short(compared[0])} → ${short(compared[1])}, median of ${repeats} batches each, recorded on ${comparison.recorded_at.slice(0, 10)}:`,
      '',
      table(
        'lrrrrr',
        [
          'Workload',
          'Jobs per second',
          'Claim to ack p50',
          'Claim to ack p95',
          'Lock wait per ack p50',
          'Batches with duplicates',
        ],
        workloads.map((key) => {
          const { jobs, workers, lease } = JSON.parse(key);
          const groups = compared.map((revision) =>
            samples.filter(
              (sample) => sample.revision === revision && JSON.stringify(sample.workload) === key,
            ),
          );
          const medians = (field) => groups.map((group) => middle(group, field));
          return [
            `${whole(jobs)} jobs, ${workers} worker${workers > 1 ? 's' : ''}, ${lease} lease`,
            change(medians('jobs_per_second'), whole),
            change(medians('latency_p50_us'), milliseconds, ' ms'),
            change(medians('latency_p95_us'), milliseconds, ' ms'),
            medians('acknowledge_lock_wait_p50_us')
              .map((value) => milliseconds(value))
              .join(' → ') + ' ms',
            groups
              .map((group) => group.filter(({ duplicated_jobs }) => duplicated_jobs > 0).length)
              .join(' → '),
          ];
        }),
      ),
    ].join('\n');
  },
  inspector() {
    const {
      sequential_to_next_paint_ms: sequential,
      random_access_to_next_paint_ms: random,
      open_file_ms: open,
      heap_after_load_mib: heap,
    } = inspector;
    const ms = (value) => `${value.toFixed(1)} ms`;
    const selection = (name, samples) => [
      name,
      samples.length,
      ms(median(samples)),
      ms(quantile(samples, 0.95)),
      ms(Math.max(...samples)),
    ];
    return [
      `One recorded batch with ${whole(inspector.events)} events, ${inspector.browser}.`,
      '',
      table(
        'lrrrr',
        ['Measure', 'Samples', 'p50', 'p95', 'Max'],
        [
          selection('Sequential scrub, until after the next paint', sequential),
          selection('Random access, until after the next paint', random),
          [
            'Open the file from memory, until rendered',
            open.length,
            ms(median(open)),
            'not reported',
            ms(Math.max(...open)),
          ],
        ],
      ),
      '',
      `The JavaScript heap measured ${Math.min(...heap).toFixed(1)} to ${Math.max(...heap).toFixed(1)} MiB after garbage collection over ${heap.length} consecutive loads.`,
    ].join('\n');
  },
};

const current = readFileSync(page, 'utf8');
const used = new Set();
const generated = current.replace(
  /(<!-- generated: (\w+) -->\n)[\s\S]*?(<!-- end -->)/g,
  (_, start, name, end) => {
    if (!tables[name]) throw new Error(`unknown table ${name}`);
    used.add(name);
    return `${start}${tables[name]()}\n${end}`;
  },
);
const unused = Object.keys(tables).filter((name) => !used.has(name));
if (unused.length > 0) throw new Error(`docs/benchmarks.md has no place for: ${unused.join(', ')}`);
if (process.argv.includes('--check')) {
  if (generated !== current) {
    console.error(
      'docs/benchmarks.md does not match the recorded data; run node scripts/bench-tables.mjs',
    );
    process.exit(1);
  }
} else {
  writeFileSync(page, generated);
}
