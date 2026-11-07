import { defineConfig, devices } from '@playwright/test';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.join(root, 'output', 'playwright');
const baseURL = process.env.APP2IT_E2E_BASE_URL ?? 'http://127.0.0.1:4173';
const sso = new URL(baseURL);
if (sso.hostname !== '127.0.0.1' && sso.hostname !== 'localhost') {
  throw new Error('Browser acceptance must target a loopback URL');
}
const ssoPort = Number(sso.port || (sso.protocol === 'https:' ? 443 : 80));
const ssoAddr = `127.0.0.1:${ssoPort}`;
const offAddr = `127.0.0.1:${ssoPort + 1}`;
const offURL = `http://${offAddr}`;

export default defineConfig({
  testDir: './e2e',
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: 0,
  workers: 1,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  outputDir: path.join(output, 'test-results'),
  reporter: [
    ['list'],
    ['html', { outputFolder: path.join(output, 'report'), open: 'never' }],
  ],
  use: {
    ...devices['Desktop Chrome'],
    baseURL,
    actionTimeout: 15_000,
    navigationTimeout: 20_000,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'retain-on-failure',
  },
  projects: [
    { name: 'chromium', testIgnore: /mobile\.spec\.ts|sso-off\.spec\.ts/ },
    {
      name: 'mobile',
      testMatch: /mobile\.spec\.ts/,
      use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true },
    },
    { name: 'sso-off', testMatch: /sso-off\.spec\.ts/, use: { baseURL: offURL } },
  ],
  webServer: [
    {
      command: `go run ./cmd/console-test-server -addr ${ssoAddr}`,
      cwd: root,
      url: `${baseURL}/healthz`,
      timeout: 300_000,
      reuseExistingServer: false,
    },
    {
      command: `go run ./cmd/console-test-server -addr ${offAddr} -sso=false`,
      cwd: root,
      url: `${offURL}/healthz`,
      timeout: 120_000,
      reuseExistingServer: false,
    },
  ],
});
