import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { expect, run, test } from '../tests/program';

const SELECTIONS = 300;
const WARMUP = 30;
const SEED = 1;
const LOADS = 10;

const round = (value: number) => Number(value.toFixed(2));

const evenly = (count: number) => Array.from({ length: count }, (_, index) => index / (count - 1));

// A seeded Fisher-Yates shuffle with the Park-Miller generator visits the same
// places as the sweep, so the two workloads differ only in their order.
function shuffled(values: number[], seed: number): number[] {
  const result = [...values];
  let state = seed;
  for (let last = result.length - 1; last > 0; last--) {
    state = (state * 48_271) % 2_147_483_647;
    const other = state % (last + 1);
    [result[last], result[other]] = [result[other] ?? 0, result[last] ?? 0];
  }
  return result;
}

const sweep = evenly(SELECTIONS);
const jumps = shuffled(sweep, SEED);

function averageDistance(positions: number[]): number {
  const distances = positions.slice(1).map((to, index) => Math.abs(to - (positions[index] ?? 0)));
  return distances.reduce((sum, distance) => sum + distance, 0) / distances.length;
}

test('random access covers the run in large jumps', () => {
  expect(jumps.toSorted((a, b) => a - b)).toEqual(sweep);
  expect(averageDistance(sweep)).toBeLessThan(0.01);
  expect(averageDistance(jumps)).toBeGreaterThan(0.3);
});

async function select(positions: number[]): Promise<number[]> {
  const slider = document.querySelector<HTMLInputElement>('input[aria-label="Time in run"]');
  if (!slider) throw new Error('no time slider');
  const nextPaint = () =>
    new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        const channel = new MessageChannel();
        channel.port1.onmessage = () => {
          resolve();
        };
        channel.port2.postMessage(null);
      });
    });
  const samples: number[] = [];
  for (const position of positions) {
    await nextPaint();
    slider.value = String(position * Number(slider.max));
    const started = performance.now();
    slider.dispatchEvent(new Event('input', { bubbles: true }));
    await nextPaint();
    samples.push(performance.now() - started);
  }
  return samples;
}

test('interaction on a 50,000-event trace', async ({ page, serve }) => {
  const output = process.env['BENCH_OUTPUT'];
  if (!output) throw new Error('set BENCH_OUTPUT to the result file');
  const directory = await mkdtemp(join(tmpdir(), 'redelivery-bench-'));
  const path = join(directory, 'large.json');
  const args = ['batch', '--jobs', '6000', '--workers', '8', '--policy', 'unkeyed'];
  await run(...args, '--trace', path);
  const text = await readFile(path, 'utf8');
  const { runs } = JSON.parse(text) as { runs: { events: unknown[] }[] };
  const events = runs[0]?.events.length ?? 0;
  expect(events).toBeGreaterThanOrEqual(50_000);

  await serve('inspect', path);
  await expect(page.getByRole('slider', { name: 'Time in run' })).toBeVisible();
  await page.getByRole('region', { name: 'Event log' }).getByLabel('Show').selectOption('run');

  const measure = async (positions: number[]) => {
    const samples = await page.evaluate(select, [...evenly(WARMUP), ...positions]);
    return samples.slice(WARMUP).map(round);
  };
  const sequential = await measure(sweep);
  const random = await measure(jumps);

  const loads = await page.evaluate(
    async ([content, count]) => {
      const input = document.querySelector<HTMLInputElement>('input[type=file]');
      const { gc } = globalThis as unknown as { gc: () => void };
      const { memory } = performance as unknown as { memory: { usedJSHeapSize: number } };
      if (!input) throw new Error('no file input');
      const results: { milliseconds: number; heap_mib: number }[] = [];
      for (let index = 0; index < count; index++) {
        const name = `load-${index}.json`;
        const transfer = new DataTransfer();
        transfer.items.add(new File([content], name));
        input.files = transfer.files;
        const started = performance.now();
        input.dispatchEvent(new Event('change', { bubbles: true }));
        while (!document.querySelector(`[title="${name}"]`)) {
          await new Promise(requestAnimationFrame);
        }
        const milliseconds = performance.now() - started;
        await new Promise((resolve) => setTimeout(resolve, 50));
        gc();
        results.push({ milliseconds, heap_mib: memory.usedJSHeapSize / 2 ** 20 });
      }
      return results;
    },
    [text, LOADS] as const,
  );

  const result = {
    recorded_at: new Date().toISOString(),
    command: `redelivery ${args.join(' ')}`,
    browser: `Chromium ${page.context().browser()?.version() ?? 'unknown'}, headless`,
    events,
    random_access: { seed: SEED, positions: jumps.map((position) => Number(position.toFixed(4))) },
    sequential_to_next_paint_ms: sequential,
    random_access_to_next_paint_ms: random,
    open_file_ms: loads.map(({ milliseconds }) => round(milliseconds)),
    heap_after_load_mib: loads.map(({ heap_mib }) => round(heap_mib)),
  };
  await writeFile(output, `${JSON.stringify(result, null, 1)}\n`);
  await rm(directory, { recursive: true });
});
