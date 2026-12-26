import { test as base, expect } from '@playwright/test';
import { execFile, spawn, type ChildProcess } from 'node:child_process';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const binary = fileURLToPath(new URL('../../bin/redelivery', import.meta.url));
export const demoTrace = fileURLToPath(new URL('../../examples/demo.json', import.meta.url));
export const fixture = (name: string) =>
  fileURLToPath(new URL(`fixtures/${name}.json`, import.meta.url));

export const run = (...args: string[]) => promisify(execFile)(binary, args);

interface Fixtures {
  serve: (...args: string[]) => Promise<string>;
}

interface WorkerFixtures {
  batchTrace: string;
}

async function inspectorURL(child: ChildProcess): Promise<string> {
  if (!child.stdout) throw new Error('the inspector has no output');
  for await (const line of createInterface(child.stdout)) {
    const url = /http:\/\/127\.0\.0\.1:\d+\//.exec(line)?.[0];
    if (url) return url;
  }
  throw new Error('the inspector exited without an address');
}

export const test = base.extend<Fixtures, WorkerFixtures>({
  serve: async ({ page }, use) => {
    const children: ChildProcess[] = [];
    const problems: string[] = [];
    page.on('pageerror', (error) => problems.push(error.message));
    page.on('console', (message) => {
      if (message.type() === 'error') problems.push(message.text());
    });
    await use(async (...args) => {
      const child = spawn(binary, args, { stdio: ['ignore', 'pipe', 'inherit'] });
      children.push(child);
      const url = await inspectorURL(child);
      await page.goto(url);
      return url;
    });
    for (const child of children) {
      const exited = new Promise((resolve) => child.once('exit', resolve));
      child.kill('SIGINT');
      expect(await exited).toBe(0);
    }
    expect(problems).toEqual([]);
  },
  batchTrace: [
    async ({ browserName }, use) => {
      const directory = await mkdtemp(join(tmpdir(), `redelivery-${browserName}-`));
      const path = join(directory, 'batch with a deliberately long descriptive file name.json');
      await run('batch', '--jobs', '200', '--fault-rate', '0.5', '--lease', '1s', '--trace', path);
      await use(path);
      await rm(directory, { recursive: true });
    },
    { scope: 'worker' },
  ],
});

export { expect };
