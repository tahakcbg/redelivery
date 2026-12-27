import type { Page } from '@playwright/test';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { demoTrace, expect, fixture, run, test } from './program';

const reveal = (page: Page) => page.getByRole('button', { name: 'Reveal receiver' }).click();
const statement = (page: Page) => page.getByRole('heading', { level: 1 });
const position = (page: Page) => page.getByRole('group', { name: 'Playback' }).locator('output');
const events = (page: Page) => page.getByRole('region', { name: 'Event log' });

const columnsCutByTheLabels = (page: Page) =>
  page.evaluate(() => {
    const labels = document.querySelector('.labels')?.getBoundingClientRect();
    if (!labels) throw new Error('no lane labels');
    return [...document.querySelectorAll('.columns button')]
      .map((column) => column.getBoundingClientRect())
      .filter(({ left, right }) => left < labels.right - 1 && right > labels.right + 1).length;
  });

test('opens on two identical client failures and reveals different ledgers', async ({
  page,
  serve,
}) => {
  await serve('inspect', demoTrace);
  await expect(statement(page)).toHaveText(
    'Both runs look the same from the worker side: connection closed before a response.',
  );
  await expect(page.getByText('Ledger A holds')).toHaveCount(0);
  await reveal(page);
  await expect(page.getByText('Ledger A holds no entry. Ledger B holds 1 entry.')).toBeVisible();
  await page.getByRole('button', { name: 'Hide receiver' }).click();
  await expect(page.getByText('Ledger A holds')).toHaveCount(0);
});

test('the runs cannot be told apart until the receiver is revealed', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  const log = events(page);
  const detail = page.getByRole('region', { name: 'Selected step', exact: true });
  const slider = page.getByRole('slider', { name: 'Step' });
  const position = (step: number) => `Step ${step} of 15`;
  const describeRun = async (name: string, option: string) => {
    await log.getByLabel('Run').selectOption(option);
    return {
      track: (
        await page.getByRole('region', { name: `Run ${name}`, exact: true }).innerText()
      ).replace(`Run ${name}`, ''),
      log: await log.locator('.rows').innerText(),
      count: await log.getByRole('heading').innerText(),
    };
  };
  for (let step = 1; step <= 7; step++) {
    await slider.fill(String(step - 1));
    await expect(slider).toHaveAttribute('aria-valuetext', position(step));
    expect(await describeRun('A', 'left')).toEqual(await describeRun('B', 'right'));
    const [first, second] = (await detail.locator('dl').allInnerTexts()).map((facts) =>
      facts.replace(/Lock wait\s+\S+ \S+/, 'Lock wait'),
    );
    expect(first).toBe(second);
    await expect(detail.getByRole('heading', { level: 3 })).toHaveText(['Run A', 'Run B']);
  }
  expect(await page.locator('body').innerHTML()).not.toMatch(/Closed (before|after) the write/);

  await reveal(page);
  await expect(page.getByRole('region', { name: 'Run A: Closed before the write' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Run B: Closed after the write' })).toBeVisible();
  await expect(detail.getByRole('heading', { level: 3 })).toHaveText([
    'AClosed before the write',
    'BClosed after the write',
  ]);
  await expect(log.getByLabel('Run').locator('option')).toHaveText([
    'A, Closed before the write',
    'B, Closed after the write',
  ]);
  await expect(log.getByRole('heading')).toHaveText('Recorded events 15');
  await page.getByRole('button', { name: 'Hide receiver' }).click();
  await expect(page.getByRole('region', { name: 'Run A', exact: true })).toBeVisible();

  await page.getByLabel('Compare').selectOption('fault.close-after-write');
  await expect(page.getByRole('region', { name: 'Run A: No key' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Run B: Stable key' })).toBeVisible();
});

test('every fault ends with the recorded number of entries', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await reveal(page);
  const outcomes: Record<string, string> = {
    'write-point.unkeyed': 'Ledger A holds 1 entry. Ledger B holds 2 entries.',
    'write-point.keyed': 'Each ledger holds 1 entry.',
    'fault.none': 'Each ledger holds 1 entry.',
    'fault.crash-before-send': 'Each ledger holds 1 entry.',
    'fault.close-before-write': 'Each ledger holds 1 entry.',
    'fault.close-after-write': 'Ledger A holds 2 entries. Ledger B holds 1 entry.',
    'fault.crash-before-ack': 'Ledger A holds 2 entries. Ledger B holds 1 entry.',
    'fault.overlap': 'Ledger A holds 2 entries. Ledger B holds 1 entry.',
  };
  for (const [comparison, outcome] of Object.entries(outcomes)) {
    await page.getByLabel('Compare').selectOption(comparison);
    await page.keyboard.press('Tab');
    await page.getByRole('slider', { name: 'Step' }).press('End');
    await expect(page.getByText(outcome)).toBeVisible();
  }
});

test('stepping hides outcomes that have not happened', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await reveal(page);
  await page.getByRole('slider', { name: 'Step' }).press('Home');
  await expect(position(page)).toHaveText('1 of 15');
  await expect(events(page).getByText('Not reached yet')).toHaveCount(13);
  await expect(page.getByRole('button', { name: 'Back' })).toBeDisabled();
  await page.getByRole('button', { name: 'Next', exact: true }).click();
  await expect(position(page)).toHaveText('2 of 15');
  await expect(events(page).getByRole('button', { name: /Job claimed/ })).toHaveCount(1);
  await page.getByRole('button', { name: 'Back' }).click();
  await expect(position(page)).toHaveText('1 of 15');
});

test('hidden receiver steps do not leak into the page', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await page.getByRole('slider', { name: 'Step' }).press('End');
  const visible = await page.locator('main').innerText();
  const names = await page
    .locator('main [aria-label], main [title]')
    .evaluateAll((elements) =>
      elements.map((element) =>
        ['aria-label', 'title'].map((name) => element.getAttribute(name) ?? '').join(' '),
      ),
    );
  expect([visible, ...names].join('\n')).not.toMatch(
    /entry written|request received|response started|: connection closed|1 entry|2 entries/i,
  );
  await expect(page.getByRole('button', { name: /Hidden receiver step/ })).not.toHaveCount(0);
});

test('keyboard shortcuts step, play and reveal', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await expect(position(page)).toHaveText('7 of 15');
  await page.keyboard.press('ArrowRight');
  await expect(position(page)).toHaveText('8 of 15');
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('Home');
  await expect(position(page)).toHaveText('1 of 15');
  await page.keyboard.press('End');
  await expect(position(page)).toHaveText('15 of 15');
  await page.keyboard.press('Shift+R');
  await expect(page.getByRole('button', { name: 'Hide receiver' })).toBeVisible();
  await page.keyboard.press('Space');
  await expect(page.getByRole('button', { name: 'Pause' })).toBeVisible();
  await expect(position(page)).toHaveText('1 of 15');
});

test('playback runs to the end and stops', async ({ page, serve }) => {
  await page.clock.install();
  await serve('inspect', demoTrace);
  await page.getByRole('slider', { name: 'Step' }).press('Home');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await page.clock.runFor(3_000);
  await expect(position(page)).toHaveText('4 of 15');
  await page.getByRole('button', { name: 'Pause' }).click();
  await page.clock.runFor(3_000);
  await expect(position(page)).toHaveText('4 of 15');
  await page.getByRole('button', { name: 'Play', exact: true }).click();
  await page.clock.runFor(20_000);
  await expect(position(page)).toHaveText('15 of 15');
  await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
});

test('timeline columns, log rows and the run selector select events', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await reveal(page);
  await page.getByRole('button', { name: 'Step 3: Request sent' }).click();
  await expect(position(page)).toHaveText('3 of 15');
  await events(page).getByLabel('Run').selectOption('right');
  await events(page).getByRole('button').nth(4).click();
  await expect(position(page)).toHaveText('5 of 15');
  await expect(events(page).getByRole('button', { name: /Entry written/ })).toHaveCount(1);
});

test('a batch can be scrubbed and filtered without losing events', async ({
  page,
  serve,
  batchTrace,
}) => {
  await serve('inspect', batchTrace);
  const jobs = page.getByRole('region', { name: 'Jobs' });
  await expect(jobs.getByText('200 of 200')).toBeVisible();
  await expect(jobs.getByLabel('Show jobs').locator('option[value=wrong]')).toBeDisabled();
  await expect(page.getByRole('row', { name: 'Duplicated requests hidden hidden' })).toBeVisible();

  await reveal(page);
  await jobs.getByLabel('Show jobs').selectOption('wrong');
  const duplicated = page.getByRole('row', { name: /^Duplicated requests/ }).getByRole('cell');
  const wrong = await duplicated.first().innerText();
  await expect(duplicated.nth(1)).toHaveText('0');
  await expect(jobs.getByText(`${wrong} of 200`)).toBeVisible();
  await jobs.getByLabel('Show jobs').selectOption('retried');
  await jobs.getByLabel('Show jobs').selectOption('faulted');

  await jobs.getByLabel('Filter by job ID').fill('nothing');
  await expect(jobs.getByText('No job matches.')).toBeVisible();
  await jobs.getByRole('button', { name: 'Clear filters' }).click();
  await jobs.getByLabel('Filter by job ID').fill('00150');
  await jobs.getByRole('button', { name: /req-00150/ }).click();
  await expect(events(page).getByRole('button', { name: /req-00150/ })).not.toHaveCount(0);

  await events(page).getByLabel('Show').selectOption('run');
  await page.getByRole('slider', { name: 'Time in run' }).press('End');
  const total = Number(await events(page).getByRole('heading').locator('span').innerText());
  await expect(events(page).locator(`li[aria-posinset="${total}"]`)).toBeVisible();
  await page.getByRole('region', { name: 'Whole run' }).getByRole('combobox').selectOption('right');
  await page.getByRole('slider', { name: 'Time in run' }).press('Home');
  await expect(position(page)).toHaveText(/^1 of/);
});

test('an empty inspector opens a file and explains bad ones', async ({ page, serve }) => {
  await serve('inspect');
  await expect(statement(page)).toHaveText('Open a trace to inspect it');
  const input = page.locator('input[type=file]');
  const files: [string, string, string][] = [
    ['empty.json', '', 'Could not open empty.json: trace is empty.'],
    ['broken.json', '{', 'Could not open broken.json: not a Redelivery trace'],
    [
      'future.json',
      '{"format":"redelivery-trace","version":7}',
      'Could not open future.json: unsupported trace version 7',
    ],
  ];
  for (const [name, content, message] of files) {
    await input.setInputFiles({
      name,
      mimeType: 'application/json',
      buffer: Buffer.from(content),
    });
    await expect(page.getByRole('alert')).toContainText(message);
  }
  await input.setInputFiles(demoTrace);
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect(page.getByLabel('Compare').locator('option')).toHaveCount(8);
});

test('demo records every scenario and serves it', async ({ page, serve }) => {
  await serve('demo');
  await expect(page.getByLabel('Compare').locator('option')).toHaveCount(8);
  await reveal(page);
  await expect(page.getByText('Ledger A holds no entry. Ledger B holds 1 entry.')).toBeVisible();
});

test('opening another trace resets the run choice, filters and reveal', async ({
  page,
  serve,
  batchTrace,
}) => {
  await serve('inspect', batchTrace);
  const whole = page.getByRole('region', { name: 'Whole run' });
  const jobs = page.getByRole('region', { name: 'Jobs' });
  await reveal(page);
  await events(page).getByLabel('Run').selectOption('right');
  await whole.getByRole('combobox').selectOption('right');
  await jobs.getByLabel('Show jobs').selectOption('wrong');

  const directory = await mkdtemp(join(tmpdir(), 'redelivery-single-'));
  const single = join(directory, 'single.json');
  await run('batch', '--jobs', '20', '--policy', 'keyed', '--lease', '1s', '--trace', single);
  await page.locator('input[type=file]').setInputFiles(single);
  await rm(directory, { recursive: true });

  await expect(jobs.getByText('20 of 20')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Reveal receiver' })).toBeVisible();
  await expect(events(page).getByLabel('Run')).toHaveCount(0);
  await page.getByRole('slider', { name: 'Step' }).press('End');
  await expect(events(page).getByText('Not reached yet')).toHaveCount(0);
  await events(page).getByRole('button').nth(2).click();
  await expect(position(page)).toHaveText(/^3 of/);
  await page.getByRole('slider', { name: 'Time in run' }).press('End');
  await expect(position(page)).not.toHaveText(/^1 of/);
});

test('changing the comparison or job starts at its own failure', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await page.getByRole('slider', { name: 'Step' }).press('End');
  await page.getByLabel('Compare').selectOption('fault.crash-before-send');
  await expect(events(page).locator('[aria-current=true]')).toContainText('Worker killed');
});

test('a finished batch that is repeated still opens', async ({ page, serve }) => {
  const directory = await mkdtemp(join(tmpdir(), 'redelivery-repeat-'));
  const path = join(directory, 'trace.json');
  const args = ['batch', '--jobs', '5', '--fault-rate', '0', '--data', join(directory, 'data')];
  await run(...args);
  await run(...args, '--trace', path);
  await serve('inspect', path);
  await rm(directory, { recursive: true });
  await expect(statement(page)).toHaveText('This session recorded no events for this job.');
  await expect(page.getByText('cover only the last session')).toBeVisible();
  await reveal(page);
  await expect(page.getByText('Each ledger holds 1 entry.')).toBeVisible();
  await expect(position(page)).toHaveText('0 of 0');
  await expect(page.getByRole('row', { name: 'Claim to ack, p50' })).toContainText('not measured');
  await expect(page.getByRole('button', { name: 'Next', exact: true })).toBeDisabled();
});

test('a failed open keeps the current trace', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await page.locator('input[type=file]').setInputFiles({
    name: 'broken.json',
    mimeType: 'application/json',
    buffer: Buffer.from('nope'),
  });
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(position(page)).toHaveText('7 of 15');
});

for (const [name, tracks] of [
  ['batch', 2],
  ['resumed', 1],
] as const) {
  test(`a new claim ends the previous lease in the ${name} fixture`, async ({ page, serve }) => {
    await serve('inspect', fixture(name));
    await page
      .getByRole('button', { name: /req-00005/ })
      .first()
      .click();
    await page.getByRole('slider', { name: 'Step' }).press('End');
    const runs = page.getByRole('region', { name: /^Run [AB]: / });
    await expect(runs).toHaveCount(tracks);
    for (const track of await runs.all()) {
      const boxes = await track
        .locator('rect.lease')
        .evaluateAll((bars) => bars.map((bar) => bar.getBoundingClientRect().toJSON() as DOMRect));
      expect(boxes).toHaveLength(name === 'batch' ? 2 : 1);
      const [first, second] = boxes;
      if (first && second) {
        expect(first.right).toBeLessThan(second.left);
        expect(first.top).toBe(second.top);
      }
      await expect(track.locator('.unrecorded')).toHaveCount(name === 'batch' ? 1 : 0);
    }
    await expect(page.getByText('A dotted lease ran out somewhere in that stretch')).toHaveCount(
      name === 'batch' ? 1 : 0,
    );
  });
}

for (const width of [360, 375, 390, 430, 768, 820, 1024, 1280, 1440, 1920]) {
  test(`layout fits ${width} pixels`, async ({ page, serve, batchTrace }) => {
    await page.setViewportSize({ width, height: 900 });
    for (const path of [demoTrace, batchTrace]) {
      await serve('inspect', path);
      await expect(statement(page)).toBeVisible();
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);
      await expect(page.getByRole('button', { name: 'Play', exact: true })).toBeVisible();
      await expect(page.getByRole('region', { name: 'Selected step', exact: true })).toContainText(
        'Ledger',
      );
      for (const key of ['Home', 'ArrowRight', 'End', 'ArrowLeft']) {
        await page.getByRole('slider', { name: 'Step' }).press(key);
        expect(await columnsCutByTheLabels(page)).toBe(0);
      }
    }
  });
}

test('fault names fit the job list and are spelled out for the selected job', async ({
  page,
  serve,
  batchTrace,
}) => {
  await serve('inspect', batchTrace);
  const jobs = page.getByRole('region', { name: 'Jobs' });
  await jobs.getByLabel('Show jobs').selectOption('faulted');
  const names = jobs.locator('small');
  await expect(names.first()).toBeVisible();
  expect(
    await names.evaluateAll((all) => all.filter((name) => name.scrollWidth > name.clientWidth)),
  ).toEqual([]);
  await jobs.getByRole('button', { name: 'Closed after write' }).first().press('Enter');
  await expect(page.getByRole('region', { name: 'Selected step', exact: true })).toContainText(
    'Connection closed after the write',
  );
});

test('a phone shows the timeline labels and scrolls to the selected step', async ({
  page,
  serve,
}) => {
  await page.setViewportSize({ width: 360, height: 780 });
  await serve('inspect', demoTrace);
  await page.getByRole('slider', { name: 'Step' }).press('End');
  await expect(page.getByText('ack', { exact: true }).first()).toBeInViewport();
  await page.getByRole('slider', { name: 'Step' }).press('Home');
  await expect(page.getByText('queued', { exact: true }).first()).toBeInViewport();
});

test('a retried batch job fits a 1440 pixel screen', async ({ page, serve, batchTrace }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await serve('inspect', batchTrace);
  await page.getByText('Closed after write', { exact: true }).first().click();
  await page.getByRole('slider', { name: 'Step' }).press('End');
  await expect(position(page)).toHaveText('15 of 15');
  await expect(page.getByText('queued', { exact: true }).first()).toBeInViewport();
});

test('comparison names are never cut', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  const cutNames = (element: HTMLSelectElement) => {
    const style = getComputedStyle(element);
    const context = document.createElement('canvas').getContext('2d');
    if (!context) throw new Error('no canvas');
    context.font = `${style.fontSize} ${style.fontFamily}`;
    const arrow = 24;
    const room = element.clientWidth - 2 * Number.parseFloat(style.paddingLeft) - arrow;
    return [...element.options]
      .map(({ text }) => text)
      .filter((text) => context.measureText(text).width > room);
  };
  for (const width of [375, 390, 768, 820]) {
    await page.setViewportSize({ width, height: 900 });
    expect(await page.getByLabel('Compare').evaluate(cutNames)).toEqual([]);
  }
});

test('the end of a phone timeline still names the failure and leads back to it', async ({
  page,
  serve,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await serve('inspect', demoTrace);
  const jump = page.getByRole('button', { name: 'Jump to failure' });
  await expect(jump).toBeDisabled();
  await expect(page.getByText('no answer', { exact: true }).first()).toBeInViewport();
  await page.getByRole('slider', { name: 'Step' }).press('Home');
  await expect(page.getByText('no answer at step 7')).toHaveCount(0);
  await page.getByRole('slider', { name: 'Step' }).press('End');
  for (const cue of await page.getByText('no answer at step 7').all()) {
    await expect(cue).toBeInViewport();
  }
  await expect(page.getByText('no answer at step 7')).toHaveCount(2);
  await jump.click();
  await expect(position(page)).toHaveText('7 of 15');
  await expect(page.getByText('no answer', { exact: true }).first()).toBeInViewport();
  await page.getByLabel('Compare').selectOption('fault.none');
  await expect(jump).toHaveCount(0);
});

test('a shared step explains both receivers', async ({ page, serve }) => {
  await serve('inspect', demoTrace);
  await page.getByLabel('Compare').selectOption('fault.close-after-write');
  const detail = page.getByRole('region', { name: 'Selected step', exact: true });
  await page.getByRole('slider', { name: 'Step' }).fill('11');
  await expect(detail.getByRole('heading', { level: 2 })).toHaveText('Hidden receiver step');
  await reveal(page);
  await expect(detail.getByRole('heading', { level: 2 })).toHaveText(
    'Entry written in A, key already recorded in B',
  );
  await expect(detail).toContainText('A: The receiver committed a new entry to ledger.db.');
  await expect(detail).toContainText('B: The unique key matched an earlier entry');
  await page.getByRole('slider', { name: 'Step' }).press('End');
  await expect(statement(page)).toHaveText(
    'Both jobs were acknowledged, after different responses.',
  );
});

test('an empty inspector opens the included demo', async ({ page, serve }) => {
  await serve('inspect');
  await page.getByRole('button', { name: 'Explore the included demo' }).click();
  await expect(page.getByLabel('Compare').locator('option')).toHaveCount(8);
  await expect(position(page)).toHaveText('7 of 15');
});
