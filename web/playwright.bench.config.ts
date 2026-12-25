import { defineConfig, devices } from '@playwright/test';

export default defineConfig({
  testDir: './bench',
  testMatch: '*.bench.ts',
  timeout: 90_000,
  reporter: 'line',
  use: {
    ...devices['Desktop Chrome'],
    viewport: { width: 1440, height: 900 },
    launchOptions: { args: ['--js-flags=--expose-gc', '--enable-precise-memory-info'] },
  },
});
