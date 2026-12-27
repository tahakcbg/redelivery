import {
  FAULTS,
  LANE_BY_KIND,
  LANES,
  type Fault,
  type Job,
  type Kind,
  type Lane,
  type Policy,
  type Run,
  type TraceDocument,
  type TraceEvent,
} from './trace';

export interface IndexedRun {
  run: Run;
  jobs: Map<string, Job>;
  eventsByJob: Map<string, TraceEvent[]>;
}

export interface Side {
  title: string;
  indexed: IndexedRun;
}

export interface Comparison {
  id: string;
  group: string;
  label: string;
  left: Side;
  right: Side | null;
  // The titles say what the receiver did, so they wait until it is revealed.
  spoils: boolean;
}

export interface Column {
  left: TraceEvent | null;
  right: TraceEvent | null;
}

export type SideName = 'left' | 'right';

export interface Span {
  attempt: number;
  from: number;
  to: number;
  row: number;
}

export interface LeaseSpan extends Span {
  knownTo: number;
}

export interface Overview {
  buckets: number;
  peak: number;
  counts: Record<Lane, Uint32Array>;
}

export type JobFilter = 'all' | 'faulted' | 'retried' | 'wrong';

export const POLICY_TITLES: Record<Policy, string> = { unkeyed: 'No key', keyed: 'Stable key' };

export const FAULT_TITLES: Record<Fault, string> = {
  none: 'No fault',
  'crash-before-send': 'Worker killed before sending',
  'close-before-write': 'Connection closed before the write',
  'close-after-write': 'Connection closed after the write',
  'crash-before-ack': 'Worker killed before acknowledging',
  overlap: 'Slow worker outlives its lease',
};

export const SHORT_FAULT_TITLES: Record<Fault, string> = {
  none: 'No fault',
  'crash-before-send': 'Killed before send',
  'close-before-write': 'Closed before write',
  'close-after-write': 'Closed after write',
  'crash-before-ack': 'Killed before ack',
  overlap: 'Outlived its lease',
};

const LEASE_ENDS: readonly Kind[] = ['acknowledged', 'released', 'dead', 'lease_expired'];
const WORK_ENDS: readonly Kind[] = ['acknowledged', 'released', 'dead', 'ack_rejected', 'killed'];
const FAILURES: readonly Kind[] = ['request_failed', 'killed', 'lease_expired', 'ack_rejected'];
const OVERVIEW_BUCKETS = 240;

export function indexRun(run: Run): IndexedRun {
  const eventsByJob = new Map<string, TraceEvent[]>();
  for (const event of run.events) {
    const events = eventsByJob.get(event.job);
    if (events) events.push(event);
    else eventsByJob.set(event.job, [event]);
  }
  return { run, jobs: new Map(run.jobs.map((job) => [job.id, job])), eventsByJob };
}

export function buildComparisons(document: TraceDocument): Comparison[] {
  const indexed = document.runs.map(indexRun);
  const scenarios = indexed.filter(({ run }) => run.clock === 'logical');
  const find = (fault: Fault, policy: Policy) =>
    scenarios.find(({ run }) => run.policy === policy && run.jobs[0]?.fault === fault);
  const comparisons: Comparison[] = [];

  for (const policy of ['unkeyed', 'keyed'] as const) {
    const before = find('close-before-write', policy);
    const after = find('close-after-write', policy);
    if (!before || !after) continue;
    comparisons.push({
      id: `write-point.${policy}`,
      group: 'Same failure for both workers',
      label: `${POLICY_TITLES[policy]}: no response in either run`,
      left: { title: 'Closed before the write', indexed: before },
      right: { title: 'Closed after the write', indexed: after },
      spoils: true,
    });
  }
  for (const fault of FAULTS) {
    const paired = pair(find(fault, 'unkeyed'), find(fault, 'keyed'));
    if (!paired) continue;
    comparisons.push({
      id: `fault.${fault}`,
      group: 'No key and stable key',
      label: FAULT_TITLES[fault],
      ...paired,
      spoils: false,
    });
  }
  const batches = indexed.filter(({ run }) => run.clock === 'wall');
  const batch = pair(
    batches.find(({ run }) => run.policy === 'unkeyed'),
    batches.find(({ run }) => run.policy === 'keyed'),
  );
  if (batch) {
    const { jobs, workers, seed } = batch.left.indexed.run.workload;
    comparisons.push({
      id: 'batch',
      group: 'Batch',
      label: `${jobs} jobs, ${workers} workers, seed ${seed}`,
      ...batch,
      spoils: false,
    });
  }
  return comparisons;
}

function pair(
  unkeyed: IndexedRun | undefined,
  keyed: IndexedRun | undefined,
): Pick<Comparison, 'left' | 'right'> | null {
  const [first, second] = [unkeyed, keyed].filter((run) => run !== undefined);
  if (!first) return null;
  const side = (indexed: IndexedRun): Side => ({
    title: POLICY_TITLES[indexed.run.policy],
    indexed,
  });
  return { left: side(first), right: second ? side(second) : null };
}

export function alignEvents(left: TraceEvent[], right: TraceEvent[]): Column[] {
  const width = right.length + 1;
  const common = new Uint16Array((left.length + 1) * width);
  const at = (row: number, column: number) => common[row * width + column] ?? 0;
  const leftKeys = left.map(alignmentKey);
  const rightKeys = right.map(alignmentKey);
  for (let row = left.length - 1; row >= 0; row--) {
    for (let column = right.length - 1; column >= 0; column--) {
      common[row * width + column] =
        leftKeys[row] === rightKeys[column]
          ? at(row + 1, column + 1) + 1
          : Math.max(at(row + 1, column), at(row, column + 1));
    }
  }
  const columns: Column[] = [];
  let row = 0;
  let column = 0;
  while (row < left.length || column < right.length) {
    const leftEvent = left[row] ?? null;
    const rightEvent = right[column] ?? null;
    if (leftEvent && rightEvent && leftKeys[row] === rightKeys[column]) {
      columns.push({ left: leftEvent, right: rightEvent });
      row++;
      column++;
    } else if (leftEvent && (!rightEvent || at(row + 1, column) >= at(row, column + 1))) {
      columns.push({ left: leftEvent, right: null });
      row++;
    } else {
      columns.push({ left: null, right: rightEvent });
      column++;
    }
  }
  return columns;
}

function alignmentKey({ kind, attempt }: TraceEvent): string {
  const effect = kind === 'recorded' || kind === 'deduplicated';
  return `${effect ? 'effect' : kind}:${attempt}`;
}

export function eventsThrough(columns: Column[], side: SideName, step: number): TraceEvent[] {
  return columns
    .slice(0, step + 1)
    .map((column) => column[side])
    .filter((event) => event !== null);
}

const atReceiver = ({ kind }: TraceEvent) => LANE_BY_KIND[kind] === 'receiver';

export function observable(events: TraceEvent[]): TraceEvent[] {
  return events.filter((event) => !atReceiver(event));
}

export function lastObservable(events: TraceEvent[]): TraceEvent | null {
  return observable(events).at(-1) ?? null;
}

// A resumed run starts with an unknown ledger. If the job never reached the
// receiver in that session, the final count was also the first one.
export function ledgerEntries(seen: TraceEvent[], job: string, run: IndexedRun): number | null {
  const observed = seen.findLast(atReceiver);
  if (observed) return observed.entries;
  if (seen[0]?.kind === 'enqueued') return 0;
  if (run.eventsByJob.get(job)?.some(atReceiver)) return null;
  return run.jobs.get(job)?.entries ?? null;
}

export function failureStep(columns: Column[], side?: SideName): number | null {
  const failed = (event: TraceEvent | null) => event !== null && FAILURES.includes(event.kind);
  const step = columns.findIndex((column) =>
    side ? failed(column[side]) : failed(column.left) || failed(column.right),
  );
  return step < 0 ? null : step;
}

// A lease ends when its worker settles the job, or at the latest when its time
// is up. In a batch nothing records that moment, so it is only known to lie
// after the last event within the lease.
export function leaseSpans(columns: Column[], side: SideName, run: Run): LeaseSpan[] {
  const spans: LeaseSpan[] = [];
  const last = columns.length - 1;
  let held: LeaseSpan | undefined;
  let holder = '';
  let deadline = 0;
  let latest = 0;
  columns.forEach((column, index) => {
    const event = column[side];
    if (!event) return;
    const own = held?.attempt === event.attempt;
    const reaped = event.kind === 'dead' && event.worker !== holder;
    const over = event.kind === 'claimed' || (own && (event.kind === 'ack_rejected' || reaped));
    if (held && own && !reaped && LEASE_ENDS.includes(event.kind)) {
      held.to = index;
      held.knownTo = index;
      held = undefined;
    } else if (held && (over || event.at_us >= deadline)) {
      held.knownTo = Math.min(held.knownTo, latest);
      if (over) {
        held.to = index;
        held = undefined;
      }
    }
    if (event.kind === 'claimed') {
      held = { attempt: event.attempt, from: index, to: last, knownTo: last, row: 0 };
      holder = event.worker;
      deadline = event.at_us + run.workload.lease_us;
      spans.push(held);
    }
    latest = index;
  });
  if (held && run.wall_us >= deadline) held.knownTo = Math.min(held.knownTo, latest);
  return spans;
}

export function workSpans(columns: Column[], side: SideName): Span[] {
  const spans: Span[] = [];
  const active = new Map<number, Span>();
  columns.forEach((column, index) => {
    const event = column[side];
    if (!event) return;
    if (event.kind === 'claimed') {
      const occupied = new Set([...active.values()].map((span) => span.row));
      let row = 0;
      while (occupied.has(row)) row++;
      const span = { attempt: event.attempt, from: index, to: columns.length - 1, row };
      active.set(event.attempt, span);
      spans.push(span);
    } else if (WORK_ENDS.includes(event.kind)) {
      const span = active.get(event.attempt);
      if (span) span.to = index;
      active.delete(event.attempt);
    }
  });
  return spans;
}

export function buildOverview(run: Run): Overview {
  const counts = {
    queue: new Uint32Array(OVERVIEW_BUCKETS),
    worker: new Uint32Array(OVERVIEW_BUCKETS),
    receiver: new Uint32Array(OVERVIEW_BUCKETS),
  };
  const scale = OVERVIEW_BUCKETS / Math.max(1, run.wall_us);
  for (const { kind, at_us } of run.events) {
    if (kind === 'enqueued') continue;
    const bucket = Math.min(OVERVIEW_BUCKETS - 1, Math.floor(at_us * scale));
    const lane = counts[LANE_BY_KIND[kind]];
    lane[bucket] = (lane[bucket] ?? 0) + 1;
  }
  const peak = Math.max(
    1,
    ...LANES.map((lane) => counts[lane].reduce((a, b) => Math.max(a, b), 0)),
  );
  return { buckets: OVERVIEW_BUCKETS, peak, counts };
}

export function eventNearest(events: TraceEvent[], at: number): TraceEvent | null {
  let low = 0;
  let high = events.length;
  while (low < high) {
    const middle = (low + high) >> 1;
    if ((events[middle]?.at_us ?? Infinity) < at) low = middle + 1;
    else high = middle;
  }
  return events[low] ?? events[events.length - 1] ?? null;
}

export function filterJobs(comparison: Comparison, query: string, filter: JobFilter): Job[] {
  const needle = query.trim().toLowerCase();
  const other = comparison.right?.indexed.jobs;
  const either = (job: Job, test: (job: Job) => boolean) => {
    const counterpart = other?.get(job.id);
    return test(job) || (counterpart !== undefined && test(counterpart));
  };
  return comparison.left.indexed.run.jobs.filter((job) => {
    if (needle && !job.id.toLowerCase().includes(needle)) return false;
    switch (filter) {
      case 'all':
        return true;
      case 'faulted':
        return job.fault !== 'none';
      case 'retried':
        return either(job, ({ attempts }) => attempts > 1);
      case 'wrong':
        return either(job, isWrong);
    }
  });
}

export function isWrong(job: Job): boolean {
  return job.state === 'open'
    ? job.entries > 1
    : job.entries !== 1 || job.recorded_units !== job.units;
}
