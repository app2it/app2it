import { defineConfig, devices } from '@playwright/test';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// MA5 live acceptance against an installed environment. Run through
// scripts/ma5-live.sh, which supplies MA5_* variables and restores grants.
// Traces stay off: they record fill() values, which include Okta passwords.
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.join(root, 'output', 'playwright-live');

export default defineConfig({
  testDir: './e2e-live',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 120_000,
  expect: { timeout: 20_000 },
  outputDir: path.join(output, 'test-results'),
  reporter: [['list'], ['html', { outputFolder: path.join(output, 'report'), open: 'never' }]],
  use: { ...devices['Desktop Chrome'], trace: 'off', screenshot: 'only-on-failure' },
  projects: [
    { name: 'preflight', testMatch: /preflight\.spec\.ts/ },
    { name: 'acceptance', testMatch: /acceptance\.spec\.ts/, dependencies: ['preflight'] },
    // Runs by itself (--project sharing), when MA5_SHARING_APP names a private app.
    ...(process.env.MA5_SHARING_APP ? [{ name: 'sharing', testMatch: /sharing\.spec\.ts/, timeout: 240_000 }] : []),
  ],
});
