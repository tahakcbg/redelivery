import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { LIMITS, parseTrace, TraceError } from './trace';

interface Fixture {
  name: string;
  text?: string;
  path?: (string | number)[];
  value?: unknown;
  error: string;
  go_only?: boolean;
}

const fixtures = new URL('../../../internal/trace/testdata/', import.meta.url);
const valid = readFileSync(new URL('valid.json', fixtures), 'utf8');
const invalid = JSON.parse(readFileSync(new URL('invalid.json', fixtures), 'utf8')) as Fixture[];

function patched(path: (string | number)[], value: unknown): string {
  const document = JSON.parse(valid) as Record<string | number, unknown>;
  let node = document;
  for (const step of path.slice(0, -1)) node = node[step] as Record<string | number, unknown>;
  node[path.at(-1) ?? ''] = value;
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

  it.each(invalid.filter(({ go_only }) => !go_only))('rejects $name', (fixture) => {
    const text = fixture.text ?? patched(fixture.path ?? [], fixture.value);
    expect(() => parseTrace(text)).toThrow(TraceError);
    expect(() => parseTrace(text)).toThrow(fixture.error);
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
