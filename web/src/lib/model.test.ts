import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import {
  alignEvents,
  buildComparisons,
  buildOverview,
  eventNearest,
  eventsThrough,
  failureStep,
  filterJobs,
  lastObservable,
  leaseSpans,
  ledgerEntries,
  workSpans,
  type Column,
  type Comparison,
} from './model';
import { describeStep, formatDuration, stateLedger, stateObservation } from './copy';
import { parseTrace, type Kind, type Run, type TraceEvent } from './trace';

const demo = parseTrace(
  readFileSync(new URL('../../../examples/demo.json', import.meta.url), 'utf8'),
);
const comparisons = buildComparisons(demo);

function comparison(id: string): Comparison {
  const found = comparisons.find((candidate) => candidate.id === id);
  if (!found) throw new Error(`no comparison ${id}`);
  return found;
}

function columnsOf({ left, right }: Comparison) {
  return alignEvents(left.indexed.run.events, right?.indexed.run.events ?? []);
}

function event(kind: Kind, attempt = 1, at_us = 0): TraceEvent {
  return {
    seq: 1,
    at_us,
    kind,
    job: 'a',
    attempt,
    worker: '',
    outcome: '',
    detail: '',
    entries: 0,
    lock_wait_us: 0,
  };
}

describe('comparisons', () => {
  it('offers both write points and every fault from the demo', () => {
    expect(comparisons.map(({ id }) => id)).toEqual([
      'write-point.unkeyed',
      'write-point.keyed',
      'fault.none',
      'fault.crash-before-send',
      'fault.close-before-write',
      'fault.close-after-write',
      'fault.crash-before-ack',
      'fault.overlap',
    ]);
  });

  it('shows a single policy without a second side', () => {
    const [only] = buildComparisons({
      ...demo,
      runs: demo.runs.filter(({ id }) => id === 'overlap.keyed'),
    });
    expect(only?.left.title).toBe('Stable key');
    expect(only?.right).toBeNull();
  });
});

describe('alignEvents', () => {
  it('leaves a gap where only one receiver wrote', () => {
    const gaps = columnsOf(comparison('write-point.unkeyed')).filter(
      ({ left, right }) => !left || !right,
    );
    expect(gaps).toHaveLength(1);
    expect(gaps[0]).toMatchObject({ left: null, right: { kind: 'recorded', attempt: 1 } });
  });

  it('puts a write and its deduplicated counterpart in one column', () => {
    const effects = columnsOf(comparison('fault.close-after-write')).filter(
      ({ left }) => left?.kind === 'recorded',
    );
    expect(effects.map(({ right }) => right?.kind)).toEqual(['recorded', 'deduplicated']);
  });

  it.each(comparisons.map((entry) => [entry.id, entry] as const))(
    'keeps every event of %s in order',
    (_, entry) => {
      const columns = columnsOf(entry);
      const last = columns.length - 1;
      expect(eventsThrough(columns, 'left', last)).toEqual(entry.left.indexed.run.events);
      expect(eventsThrough(columns, 'right', last)).toEqual(entry.right?.indexed.run.events);
    },
  );

  it('handles an empty side', () => {
    expect(alignEvents([], [event('claimed')])).toEqual([{ left: null, right: event('claimed') }]);
    expect(alignEvents([], [])).toEqual([]);
  });
});

describe('what each side knows', () => {
  it('reports the same observation for both closed connections', () => {
    const entry = comparison('write-point.unkeyed');
    const columns = columnsOf(entry);
    const failure = columns.findIndex(({ left }) => left?.kind === 'request_failed');
    const left = eventsThrough(columns, 'left', failure);
    const right = eventsThrough(columns, 'right', failure);
    expect(stateObservation(left, right)).toBe(
      'Both runs look the same from the worker side: connection closed before a response.',
    );
    const { left: first, right: second } = entry;
    expect(second).not.toBeNull();
    if (!second) return;
    expect(
      stateLedger(
        ledgerEntries(left, 'req-042', first.indexed),
        ledgerEntries(right, 'req-042', second.indexed),
      ),
    ).toBe('Ledger A holds no entry. Ledger B holds 1 entry.');
  });

  it.each([
    ['write-point.unkeyed', 'Both runs look the same from the worker side: an acknowledged job.'],
    ['write-point.keyed', 'Both jobs were acknowledged, after different responses.'],
    [
      'fault.crash-before-send',
      'Both runs look the same from the worker side: an acknowledged job.',
    ],
    ['fault.close-after-write', 'Both jobs were acknowledged, after different responses.'],
    ['fault.crash-before-ack', 'Both jobs were acknowledged, after different responses.'],
    ['fault.overlap', 'Both late results were rejected, after different responses.'],
  ])('ends %s without claiming more than the workers saw', (id, headline) => {
    const { left, right } = comparison(id);
    expect(stateObservation(left.indexed.run.events, right?.indexed.run.events ?? null)).toBe(
      headline,
    );
  });

  it('separates a shared outcome from the attempts before it', () => {
    const once = [event('claimed'), event('sent'), event('responded'), event('acknowledged')];
    const twice = [
      event('claimed'),
      event('killed'),
      ...once.map((step) => ({ ...step, attempt: 2 })),
    ];
    expect(stateObservation(once, twice)).toBe('Both jobs were acknowledged.');
    const dead = [...twice.slice(0, -1), event('dead', 2)];
    expect(stateObservation([event('claimed'), event('dead')], dead)).toBe(
      'Both jobs were dead-lettered.',
    );
    expect(stateObservation([], once)).toBe(
      'Run A shows no step so far. Run B shows an acknowledged job.',
    );
  });

  it('counts earlier attempts when a job is claimed again', () => {
    expect(stateObservation([event('claimed')], null)).toBe(
      'The worker side shows a claimed job, nothing sent.',
    );
    const again = [event('claimed'), event('sent'), event('killed'), event('claimed', 2)];
    expect(stateObservation(again, again)).toBe(
      'Both runs look the same from the worker side: a job claimed for attempt 2.',
    );
  });

  it('never treats a receiver event as observable', () => {
    expect(lastObservable([event('sent'), event('recorded')])?.kind).toBe('sent');
    expect(lastObservable([event('received')])).toBeNull();
  });

  it('knows the ledger of a resumed job only when the session shows it', () => {
    const { run, jobs } = comparison('fault.none').left.indexed;
    const [job] = run.jobs;
    if (!job) throw new Error('no job');
    const session = (events: TraceEvent[]) => ({
      run,
      jobs: new Map([...jobs, ['a', { ...job, id: 'a', entries: 2 }]]),
      eventsByJob: new Map([['a', events]]),
    });
    const claimed = [event('claimed', 2)];
    const reached = [...claimed, { ...event('received', 2), entries: 1 }];
    expect(ledgerEntries(claimed, 'a', session(reached))).toBeNull();
    expect(ledgerEntries(reached, 'a', session(reached))).toBe(1);
    expect(ledgerEntries([], 'a', session([]))).toBe(2);
    expect(ledgerEntries(claimed, 'a', session(claimed))).toBe(2);
    expect(ledgerEntries([event('enqueued', 0)], 'a', session(reached))).toBe(0);
    expect(stateLedger(null, null)).toBe('Each ledger holds an unknown number of entries.');
    expect(stateLedger(null)).toBe('The ledger holds an unknown number of entries.');
  });

  it('describes both receivers when they share a step', () => {
    const effect = { left: event('recorded'), right: event('deduplicated') };
    expect(describeStep(effect, true, true)).toEqual({
      title: 'Entry written in A, key already recorded in B',
      meanings: [
        'A: The receiver committed a new entry to ledger.db.',
        'B: The unique key matched an earlier entry with the same payload, so nothing was added.',
      ],
    });
    expect(describeStep(effect, true, false).title).toBe('Hidden receiver step');
    const single = { left: null, right: event('recorded') };
    expect(describeStep(single, true, true).title).toBe('Entry written in B only');
    expect(describeStep({ left: event('sent'), right: null }, false, true).title).toBe(
      'Request sent',
    );
  });

  it('finds the first failure on either side', () => {
    const at = (id: string) => failureStep(columnsOf(comparison(id)));
    expect(at('fault.none')).toBeNull();
    expect(at('write-point.unkeyed')).toBe(6);
    expect(at('fault.overlap')).toBe(8);
    const columns = [
      { left: event('claimed'), right: null },
      { left: null, right: event('killed') },
    ];
    expect(failureStep(columns)).toBe(1);
    expect(failureStep(columns, 'left')).toBeNull();
  });
});

describe('spans', () => {
  it('stacks overlapping workers but not their leases', () => {
    const columns = columnsOf(comparison('fault.overlap'));
    expect(workSpans(columns, 'left').map(({ row }) => row)).toEqual([0, 1]);
    expect(
      leaseSpans(columns, 'left', comparison('fault.overlap').left.indexed.run).map(
        ({ row }) => row,
      ),
    ).toEqual([0, 0]);
  });

  it('reuses the row after a killed worker', () => {
    const columns = columnsOf(comparison('fault.crash-before-ack'));
    const [first, second] = workSpans(columns, 'left');
    expect(columns[first?.to ?? -1]?.left?.kind).toBe('killed');
    expect(second?.row).toBe(0);
  });
});

describe('leases in recorded batches', () => {
  const load = (name: string) =>
    parseTrace(readFileSync(new URL(`../../tests/fixtures/${name}.json`, import.meta.url), 'utf8'));
  const single = (run: Run, job: string) =>
    alignEvents(
      run.events.filter((event) => event.job === job),
      [],
    );
  const kindAt = (columns: Column[], index: number | undefined) => columns[index ?? -1]?.left?.kind;

  it.each(
    load('batch').runs.flatMap((run) => run.jobs.map((job) => [run.policy, job, run] as const)),
  )('gives a job in the %s run one lease at a time', (_, job, run) => {
    const columns = single(run, job.id);
    const leases = leaseSpans(columns, 'left', run);
    expect(leases.map(({ attempt }) => attempt)).toEqual([1, 2]);
    const [first, second] = leases;
    if (!first || !second) return;
    expect(first.to).toBeLessThanOrEqual(second.from);
    expect(kindAt(columns, second.to)).toBe('acknowledged');
    expect(leases.map(({ row }) => row)).toEqual([0, 0]);
    const killed = job.fault === 'crash-before-send' || job.fault === 'crash-before-ack';
    expect(kindAt(columns, first.knownTo)).toBe(killed ? 'killed' : 'released');
    expect(kindAt(columns, first.to)).toBe(killed ? 'claimed' : 'released');
  });

  it('ends the worker, but not its lease, when the worker is killed', () => {
    const [run] = load('batch').runs;
    if (!run) throw new Error('fixture has no runs');
    const columns = single(run, 'req-00005');
    const [lease] = leaseSpans(columns, 'left', run);
    const [work] = workSpans(columns, 'left');
    expect(kindAt(columns, work?.to)).toBe('killed');
    expect(lease?.to).toBeGreaterThan(work?.to ?? Infinity);
  });

  it('keeps leases apart when two runs are aligned', () => {
    const { runs } = load('batch');
    const [run] = runs;
    if (!run) throw new Error('fixture has no runs');
    const [left, right] = runs.map((run) => run.events.filter(({ job }) => job === 'req-00005'));
    const columns = alignEvents(left ?? [], right ?? []);
    for (const side of ['left', 'right'] as const) {
      const [first, second] = leaseSpans(columns, side, run);
      expect(first?.to).toBe(second?.from);
    }
  });

  it('leaves the lease of a killed worker open when the run was interrupted', () => {
    const [run] = load('interrupted').runs;
    if (!run) throw new Error('fixture has no runs');
    const columns = single(run, 'req-00005');
    const last = columns.length - 1;
    expect(leaseSpans(columns, 'left', run)).toEqual([
      { attempt: 1, from: 1, to: last, knownTo: last, row: 0 },
    ]);
  });

  it('starts a resumed trace at the first lease it recorded', () => {
    const [run] = load('resumed').runs;
    if (!run) throw new Error('fixture has no runs');
    const columns = single(run, 'req-00005');
    expect(leaseSpans(columns, 'left', run)).toEqual([
      { attempt: 2, from: 0, to: 6, knownTo: 6, row: 0 },
    ]);
  });

  it('prefers a recorded expiry to the next claim', () => {
    const columns = columnsOf(comparison('fault.overlap'));
    const [first] = leaseSpans(columns, 'left', comparison('fault.overlap').left.indexed.run);
    expect(kindAt(columns, first?.to)).toBe('lease_expired');
    expect(first?.knownTo).toBe(first?.to);
  });
});

describe('leases that run out', () => {
  const columnsAt = (...events: [Kind, number, number][]) =>
    alignEvents(
      events.map(([kind, attempt, at]) => event(kind, attempt, at)),
      [],
    );
  const runFor = (wall_us: number): Run => {
    const { run } = comparison('fault.overlap').left.indexed;
    return { ...run, wall_us, workload: { ...run.workload, lease_us: 100 } };
  };

  it('ends at a rejected acknowledgement, not at the next claim', () => {
    const columns = columnsAt(
      ['claimed', 1, 0],
      ['responded', 1, 10],
      ['ack_rejected', 1, 442],
      ['claimed', 2, 645],
    );
    expect(leaseSpans(columns, 'left', runFor(1000))).toMatchObject([
      { attempt: 1, from: 0, knownTo: 1, to: 2 },
      { attempt: 2, from: 3, knownTo: 3, to: 3 },
    ]);
  });

  it('is not known to last past its time', () => {
    const columns = columnsAt(['claimed', 1, 0], ['sent', 1, 10], ['responded', 1, 150]);
    expect(leaseSpans(columns, 'left', runFor(1000))).toMatchObject([
      { from: 0, knownTo: 1, to: 2 },
    ]);
  });

  it('lasted to an accepted acknowledgement, even one recorded late', () => {
    const columns = columnsAt(['claimed', 1, 0], ['responded', 1, 105], ['acknowledged', 1, 110]);
    expect(leaseSpans(columns, 'left', runFor(1000))).toMatchObject([
      { from: 0, knownTo: 2, to: 2 },
    ]);
  });

  it('ignores a stale worker while another holds the lease', () => {
    const columns = columnsAt(
      ['claimed', 1, 0],
      ['claimed', 2, 120],
      ['ack_rejected', 1, 130],
      ['acknowledged', 2, 140],
    );
    expect(leaseSpans(columns, 'left', runFor(1000))).toMatchObject([
      { attempt: 1, knownTo: 0, to: 1 },
      { attempt: 2, knownTo: 3, to: 3 },
    ]);
  });

  it('is not extended by the events of the other run', () => {
    const own = [event('claimed', 1, 0), event('killed', 1, 1)];
    const other = [event('claimed', 1, 0), event('killed', 1, 1), event('claimed', 2, 110)];
    const columns = alignEvents(own, other);
    expect(leaseSpans(columns, 'left', runFor(700))).toMatchObject([{ knownTo: 1, to: 2 }]);
    expect(leaseSpans(columns, 'left', runFor(50))).toMatchObject([{ knownTo: 2, to: 2 }]);
  });

  it('ran out before another worker gave up on the job', () => {
    const by = (worker: string, kind: Kind, at: number) => ({ ...event(kind, 1, at), worker });
    const reaped = [by('a', 'claimed', 0), by('a', 'killed', 1), by('b', 'dead', 102)];
    const rejected = [by('a', 'claimed', 0), by('a', 'sent', 1), by('a', 'dead', 20)];
    expect(leaseSpans(alignEvents(reaped, []), 'left', runFor(200))).toMatchObject([
      { knownTo: 1, to: 2 },
    ]);
    expect(leaseSpans(alignEvents(rejected, []), 'left', runFor(200))).toMatchObject([
      { knownTo: 2, to: 2 },
    ]);
  });
});

describe('batch helpers', () => {
  const events = [100, 200, 200, 900].map((at, index) => ({
    ...event('sent', 1, at),
    seq: index + 1,
  }));

  it('finds the first event at or after a time', () => {
    expect(eventNearest(events, 0)?.seq).toBe(1);
    expect(eventNearest(events, 150)?.seq).toBe(2);
    expect(eventNearest(events, 5000)?.seq).toBe(4);
    expect(eventNearest([], 1)).toBeNull();
  });

  it('counts every event once in the overview', () => {
    const [run] = demo.runs;
    if (!run) throw new Error('demo has no runs');
    const overview = buildOverview({ ...run, wall_us: 900, events });
    expect(overview.counts.worker.reduce((sum, value) => sum + value, 0)).toBe(4);
    expect(overview.peak).toBe(2);
  });

  it('filters by ID, fault, retries and wrong entries', () => {
    const entry = comparison('fault.close-after-write');
    expect(filterJobs(entry, 'REQ-04', 'all')).toHaveLength(1);
    expect(filterJobs(entry, 'other', 'all')).toHaveLength(0);
    expect(filterJobs(entry, '', 'faulted')).toHaveLength(1);
    expect(filterJobs(entry, '', 'wrong')).toHaveLength(1);
    expect(filterJobs(comparison('fault.none'), '', 'retried')).toHaveLength(0);
    expect(filterJobs(comparison('fault.none'), '', 'wrong')).toHaveLength(0);
  });
});

describe('formatDuration', () => {
  it.each([
    [0, '0 s'],
    [42, '42 µs'],
    [1_234, '1.23 ms'],
    [100_000, '100 ms'],
    [2_000_000, '2 s'],
    [2_646_363, '2.65 s'],
  ])('formats %i', (value, text) => {
    expect(formatDuration(value)).toBe(text);
  });
});
