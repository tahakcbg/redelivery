import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { LIMITS, parseTrace, TraceError } from './trace';

interface Fixture {
  name: string;
  text?: string;
  path?: (string | number)[];
  value?: unknown;
  remove?: boolean;
  error?: string;
  go_only?: boolean;
}

const fixtures = new URL('../../../internal/trace/testdata/', import.meta.url);
const valid = readFileSync(new URL('valid.json', fixtures), 'utf8');
const cases = JSON.parse(readFileSync(new URL('cases.json', fixtures), 'utf8')) as Fixture[];

function patched(path: (string | number)[], value: unknown, remove = false): string {
  const document = JSON.parse(valid) as Record<string | number, unknown>;
  let node = document;
  for (const step of path.slice(0, -1)) node = node[step] as Record<string | number, unknown>;
  const last = path.at(-1) ?? '';
  if (remove) Reflect.deleteProperty(node, last);
  else node[last] = value;
  return JSON.stringify(document);
}

describe('parseTrace', () => {
  it('reads the trace recorded by the Go encoder', () => {
    const { runs, environment } = parseTrace(valid);
    expect(environment.tool).toMatch(/^redelivery /);
    expect(runs[0]?.jobs[0]).toMatchObject({ id: 'req-042', entries: 1, state: 'done' });
    expect(runs[0]?.events.map(({ kind }) => kind)).toEqual([
      'enqueued',
      'claimed',
      'sent',
      'received',
      'recorded',
      'replied',
      'responded',
      'acknowledged',
    ]);
  });

  it.each(cases.filter(({ go_only }) => !go_only))('agrees with Go on $name', (fixture) => {
    const text = fixture.text ?? patched(fixture.path ?? [], fixture.value, fixture.remove);
    if (fixture.error === undefined) {
      expect(parseTrace(text).runs).toHaveLength(1);
      return;
    }
    expect(() => parseTrace(text)).toThrow(TraceError);
    expect(() => parseTrace(text)).toThrow(fixture.error);
  });

  it('accepts exactly the event limit', { timeout: 30_000 }, () => {
    const names = Array.from({ length: LIMITS.events / LIMITS.jobEvents + 1 }, (_, i) => String(i));
    const events = Array.from({ length: LIMITS.events + 1 }, (_, index) => ({
      seq: index + 1,
      at_us: 0,
      kind: 'enqueued',
      job: names[index % names.length],
      attempt: 0,
    }));
    const document = JSON.parse(valid) as { runs: Record<string, unknown>[] };
    const run = document.runs[0] ?? {};
    run['workload'] = { ...(run['workload'] as object), jobs: names.length };
    run['jobs'] = names.map((id) => ({
      id,
      units: 1,
      fault: 'none',
      state: 'open',
      attempts: 0,
      entries: 0,
      recorded_units: 0,
    }));
    run['events'] = events;
    expect(() => parseTrace(JSON.stringify(document))).toThrow('500001 events, limit is 500000');
    events.pop();
    expect(parseTrace(JSON.stringify(document)).runs[0]?.events).toHaveLength(LIMITS.events);
  });

  it('rejects a job with too many events', () => {
    const extra = Array.from({ length: LIMITS.jobEvents + 1 }, (_, index) => ({
      seq: index + 1,
      at_us: 0,
      kind: 'enqueued',
      job: 'req-042',
      attempt: 0,
    }));
    expect(() => parseTrace(patched(['runs', 0, 'events'], extra))).toThrow(
      'job req-042 has more than 1000 events',
    );
  });

  it('rejects a trace with too many runs', () => {
    const { runs } = JSON.parse(valid) as { runs: { id: string }[] };
    const copies = Array.from({ length: LIMITS.runs + 1 }, (_, index) => ({
      ...runs[0],
      id: String(index),
    }));
    expect(() => parseTrace(patched(['runs'], copies))).toThrow('17 runs');
  });
});
