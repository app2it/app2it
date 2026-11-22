import { defineConfig, devices } from '@playwright/test';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// App2it sign-in end to end: the control-plane test server, the edge harness
// running pkg/router/edge.js, and an app using the Node SDK. App hosts are
// http://<label>.app2it.localhost:4191; Chromium resolves *.localhost to
// loopback and keeps __Host- cookies there.
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.join(root, 'output', 'playwright-appauth');

export default defineConfig({
  testDir: './e2e-appauth',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  timeout: 150_000,
  expect: { timeout: 15_000 },
  outputDir: path.join(output, 'test-results'),
  reporter: [['list'], ['html', { outputFolder: path.join(output, 'report'), open: 'never' }]],
  use: { ...devices['Desktop Chrome'], trace: 'retain-on-failure', screenshot: 'only-on-failure' },
  webServer: [
    {
      command: 'go run ./cmd/appauth-test-server -addr 127.0.0.1:4193 -edge-port 4191 -token-lifetime 60s',
      cwd: root, url: 'http://127.0.0.1:4193/healthz', timeout: 300_000, reuseExistingServer: false,
      // SIGTERM lets the server delete its Keycloak realm and container.
      gracefulShutdown: { signal: 'SIGTERM', timeout: 30_000 },
    },
    {
      command: 'npm --prefix ../sdk/node run build && node e2e-appauth/fixture-app.mjs',
      url: 'http://127.0.0.1:4192/healthz', timeout: 120_000, reuseExistingServer: false,
    },
    {
      command: 'node e2e-appauth/harness.mjs',
      env: { RENEW_BEFORE: '20' },
      url: 'http://127.0.0.1:4191/_harness/healthz', timeout: 60_000, reuseExistingServer: false,
    },
  ],
});
