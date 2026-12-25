import type { Page } from '@playwright/test';
import { demoTrace, expect, test } from './program';

const reveal = (page: Page) => page.getByRole('button', { name: 'Reveal receiver' }).click();
const statement = (page: Page) => page.getByRole('heading', { level: 1 });
const position = (page: Page) => page.getByRole('group', { name: 'Playback' }).locator('output');
const events = (page: Page) => page.getByRole('region', { name: 'Event log' });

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
  const text = await page.locator('main').innerText();
  expect(text).not.toMatch(/entry written|request received|1 entry|2 entries/i);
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
  await page.keyboard.press('r');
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

for (const [name, width, height] of [
  ['phone', 360, 740],
  ['tablet', 820, 1180],
  ['laptop', 1100, 800],
  ['wide', 1920, 1080],
] as const) {
  test(`layout fits a ${name}`, async ({ page, serve, batchTrace }) => {
    await page.setViewportSize({ width, height });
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
    }
  });
}
