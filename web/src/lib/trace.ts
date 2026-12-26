export const LIMITS = {
  bytes: 64 * 1024 * 1024,
  runs: 16,
  jobs: 10_000,
  events: 500_000,
  text: 256,
  jobEvents: 1_000,
  attempts: 20,
} as const;

const FORMAT = 'redelivery-trace';
const VERSION = 1;

export const POLICIES = ['unkeyed', 'keyed'] as const;
export const FAULTS = [
  'none',
  'crash-before-send',
  'close-before-write',
  'close-after-write',
  'crash-before-ack',
  'overlap',
] as const;
const CLOCKS = ['logical', 'wall'] as const;
const STATUSES = ['complete', 'interrupted'] as const;
const STATES = ['open', 'done', 'dead'] as const;

export const LANES = ['queue', 'worker', 'receiver'] as const;
export const LANE_BY_KIND = {
  enqueued: 'queue',
  claimed: 'queue',
  lease_expired: 'queue',
  acknowledged: 'queue',
  ack_rejected: 'queue',
  released: 'queue',
  dead: 'queue',
  sent: 'worker',
  responded: 'worker',
  request_failed: 'worker',
  paused: 'worker',
  resumed: 'worker',
  killed: 'worker',
  received: 'receiver',
  recorded: 'receiver',
  deduplicated: 'receiver',
  refused: 'receiver',
  replied: 'receiver',
  connection_closed: 'receiver',
} as const satisfies Record<string, (typeof LANES)[number]>;

export type Lane = (typeof LANES)[number];
export type Kind = keyof typeof LANE_BY_KIND;
export type Policy = (typeof POLICIES)[number];
export type Fault = (typeof FAULTS)[number];

const KINDS = Object.keys(LANE_BY_KIND) as Kind[];

const SUMMARY_FIELDS = [
  'done',
  'dead',
  'open',
  'attempts',
  'retries',
  'requests',
  'stale_acks',
  'entries',
  'missing_jobs',
  'duplicated_jobs',
  'extra_entries',
  'wrong_unit_jobs',
  'jobs_per_second',
  'latency_samples',
  'latency_p50_us',
  'latency_p95_us',
  'queue_lock_wait_us',
  'queue_lock_wait_p95_us',
] as const;

const WORKLOAD_FIELDS = [
  'seed',
  'jobs',
  'workers',
  'fault_rate',
  'max_attempts',
  'lease_us',
  'retry_delay_us',
  'request_timeout_us',
] as const;

export type Summary = Record<(typeof SUMMARY_FIELDS)[number], number>;
export type Workload = Record<(typeof WORKLOAD_FIELDS)[number], number>;

export interface TraceEvent {
  seq: number;
  at_us: number;
  kind: Kind;
  job: string;
  attempt: number;
  worker: string;
  outcome: string;
  detail: string;
  entries: number;
  lock_wait_us: number;
}

export interface Job {
  id: string;
  units: number;
  fault: Fault;
  state: (typeof STATES)[number];
  attempts: number;
  entries: number;
  recorded_units: number;
}

export interface Run {
  id: string;
  policy: Policy;
  clock: (typeof CLOCKS)[number];
  status: (typeof STATUSES)[number];
  resumed: boolean;
  workload: Workload;
  wall_us: number;
  jobs: Job[];
  events: TraceEvent[];
  summary: Summary;
}

export interface TraceDocument {
  environment: Record<'tool' | 'go' | 'sqlite' | 'os' | 'arch', string>;
  runs: Run[];
}

export class TraceError extends Error {}

const PRINTABLE = /^(?:(?!\uFFFD)[\p{L}\p{M}\p{N}\p{P}\p{S} ])*$/u;

type Fields = Record<string, unknown>;

export function parseTrace(text: string): TraceDocument {
  if (text.trim() === '') throw new TraceError('trace is empty');
  let decoded: unknown;
  try {
    decoded = JSON.parse(text);
  } catch (error) {
    throw new TraceError('not a Redelivery trace: the file is not valid JSON', { cause: error });
  }
  if (!isFields(decoded) || decoded['format'] !== FORMAT) {
    throw new TraceError('not a Redelivery trace: the format marker is missing');
  }
  if (decoded['version'] !== VERSION) {
    throw new TraceError(
      `unsupported trace version ${String(decoded['version'])}: this build reads version ${VERSION}`,
    );
  }
  try {
    return readDocument(decoded);
  } catch (error) {
    if (!(error instanceof TraceError)) throw error;
    throw new TraceError(`invalid trace: ${error.message}`, { cause: error });
  }
}

function readDocument(value: Fields): TraceDocument {
  const fields = record(value, 'document', ['format', 'version', 'environment', 'runs']);
  const names = ['tool', 'go', 'sqlite', 'os', 'arch'] as const;
  const environment = record(fields['environment'], 'environment', names);
  const runs = list(fields['runs'], 'runs');
  if (runs.length === 0 || runs.length > LIMITS.runs) {
    throw new TraceError(`${runs.length} runs, want 1 to ${LIMITS.runs}`);
  }
  const seen = new Set<string>();
  let events = 0;
  const parsed = runs.map((entry) => {
    const run = readRun(entry);
    if (run.id === '' || seen.has(run.id)) throw new TraceError('a run ID is empty or repeated');
    seen.add(run.id);
    events += run.events.length;
    return run;
  });
  if (events > LIMITS.events) {
    throw new TraceError(`${events} events, limit is ${LIMITS.events}`);
  }
  return { environment: strings(environment, names), runs: parsed };
}

function readRun(value: unknown): Run {
  const fields = record(value, 'run', [
    'id',
    'policy',
    'clock',
    'status',
    'resumed',
    'workload',
    'wall_us',
    'jobs',
    'events',
    'summary',
  ]);
  const workload = numbers(
    record(fields['workload'], 'workload', WORKLOAD_FIELDS),
    WORKLOAD_FIELDS,
    'fault_rate',
  );
  if (
    workload.workers < 1 ||
    workload.max_attempts < 1 ||
    workload.max_attempts > LIMITS.attempts
  ) {
    throw new TraceError('workload limits are out of range');
  }
  if (workload.fault_rate > 1) throw new TraceError('fault rate is outside 0 to 1');
  const jobs = list(fields['jobs'], 'jobs');
  if (jobs.length === 0 || jobs.length > LIMITS.jobs || jobs.length !== workload.jobs) {
    throw new TraceError(`${jobs.length} jobs listed for a workload of ${workload.jobs}`);
  }
  const attempts = new Map<string, number>();
  const parsedJobs = jobs.map((entry) => {
    const job = readJob(entry, workload.max_attempts);
    if (attempts.has(job.id)) throw new TraceError(`job ${job.id} is listed twice`);
    attempts.set(job.id, job.attempts);
    return job;
  });
  const recorded = new Map<string, number>();
  let previous = 0;
  const events = list(fields['events'], 'events').map((entry, index) => {
    const event = readEvent(entry, index + 1, attempts);
    if (event.at_us < previous) throw new TraceError(`event ${event.seq} has a time out of order`);
    previous = event.at_us;
    const total = (recorded.get(event.job) ?? 0) + 1;
    if (total > LIMITS.jobEvents) {
      throw new TraceError(`job ${event.job} has more than ${LIMITS.jobEvents} events`);
    }
    recorded.set(event.job, total);
    return event;
  });
  if (typeof fields['resumed'] !== 'boolean') throw new TraceError('resumed is not true or false');
  return {
    id: string(fields['id'], 'run ID'),
    policy: oneOf(fields['policy'], POLICIES, 'policy'),
    clock: oneOf(fields['clock'], CLOCKS, 'clock'),
    status: oneOf(fields['status'], STATUSES, 'status'),
    resumed: fields['resumed'],
    workload,
    wall_us: count(fields['wall_us'], 'wall_us'),
    jobs: parsedJobs,
    events,
    summary: numbers(
      record(fields['summary'], 'summary', SUMMARY_FIELDS),
      SUMMARY_FIELDS,
      'jobs_per_second',
    ),
  };
}

function readJob(value: unknown, maxAttempts: number): Job {
  const fields = record(value, 'job', [
    'id',
    'units',
    'fault',
    'state',
    'attempts',
    'entries',
    'recorded_units',
  ]);
  const job: Job = {
    id: string(fields['id'], 'job ID'),
    units: count(fields['units'], 'units'),
    fault: oneOf(fields['fault'], FAULTS, 'fault'),
    state: oneOf(fields['state'], STATES, 'state'),
    attempts: count(fields['attempts'], 'attempts'),
    entries: count(fields['entries'], 'entries'),
    recorded_units: count(fields['recorded_units'], 'recorded_units'),
  };
  if (job.id === '') throw new TraceError('a job has an empty ID');
  if (job.units < 1 || job.attempts > maxAttempts || job.entries > maxAttempts) {
    throw new TraceError(`job ${job.id} has counts out of range`);
  }
  return job;
}

function readEvent(value: unknown, position: number, attempts: Map<string, number>): TraceEvent {
  const fields = record(
    value,
    'event',
    ['seq', 'at_us', 'kind', 'job', 'attempt'],
    ['worker', 'outcome', 'detail', 'entries', 'lock_wait_us'],
  );
  const seq = count(fields['seq'], 'seq');
  if (seq !== position) throw new TraceError(`event ${position} has sequence ${seq}`);
  const job = string(fields['job'], 'event job');
  const limit = attempts.get(job);
  if (limit === undefined) throw new TraceError(`event ${seq} names unknown job ${job}`);
  const kind = oneOf(fields['kind'], KINDS, 'kind');
  const attempt = count(fields['attempt'], 'attempt');
  if (kind === 'enqueued' ? attempt !== 0 : attempt < 1 || attempt > limit) {
    throw new TraceError(`event ${seq}: attempt ${attempt} is out of range`);
  }
  const text = (name: string) => (name in fields ? string(fields[name], name) : '');
  const whole = (name: string) => (name in fields ? count(fields[name], name) : 0);
  const entries = whole('entries');
  if (entries > limit) throw new TraceError(`event ${seq}: entry count is out of range`);
  return {
    seq,
    at_us: count(fields['at_us'], 'at_us'),
    kind,
    job,
    attempt,
    worker: text('worker'),
    outcome: text('outcome'),
    detail: text('detail'),
    entries,
    lock_wait_us: whole('lock_wait_us'),
  };
}

function isFields(value: unknown): value is Fields {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function record(
  value: unknown,
  what: string,
  required: readonly string[],
  optional: readonly string[] = [],
): Fields {
  if (!isFields(value)) throw new TraceError(`${what} is not an object`);
  for (const name of required) {
    if (!(name in value)) throw new TraceError(`${what} has no ${name}`);
  }
  for (const name in value) {
    if (!required.includes(name) && !optional.includes(name)) {
      throw new TraceError(`${what} has an unknown field ${JSON.stringify(name.slice(0, 40))}`);
    }
  }
  return value;
}

function list(value: unknown, what: string): unknown[] {
  if (!Array.isArray(value)) throw new TraceError(`${what} is not a list`);
  return value;
}

function string(value: unknown, what: string): string {
  if (typeof value !== 'string') throw new TraceError(`${what} is not text`);
  if (
    !PRINTABLE.test(value) ||
    (value.length > LIMITS.text && Array.from(value).length > LIMITS.text)
  ) {
    throw new TraceError(`${what} text is unreadable or too long`);
  }
  return value;
}

function count(value: unknown, what: string): number {
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
    throw new TraceError(`${what} is not a whole number`);
  }
  return value;
}

function oneOf<T extends string>(value: unknown, allowed: readonly T[], what: string): T {
  const match = allowed.find((candidate) => candidate === value);
  if (match === undefined) {
    throw new TraceError(`unknown ${what} ${JSON.stringify(String(value).slice(0, 40))}`);
  }
  return match;
}

function numbers<K extends string>(
  fields: Fields,
  names: readonly K[],
  fractional: K,
): Record<K, number> {
  const entries = names.map((name) => {
    const value = fields[name];
    if (name !== fractional) return [name, count(value, name)];
    if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) {
      throw new TraceError(`${name} is not a positive number or zero`);
    }
    return [name, value];
  });
  return Object.fromEntries(entries) as Record<K, number>;
}

function strings<K extends string>(fields: Fields, names: readonly K[]): Record<K, string> {
  return Object.fromEntries(names.map((name) => [name, string(fields[name], name)])) as Record<
    K,
    string
  >;
}
