import { expect, test } from '@playwright/test';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { loadFixtures, signIn, type Fixtures } from './support';

// Captures console and approved-mockup screenshots side by side for a human
// structural review. It asserts nothing about pixels: the mockups use sample
// data and screens the console does not have yet (quotas, health).
// Run with APP2IT_E2E_MOCKUP_SCREENSHOTS=1.

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const shots = path.join(repo, 'output', 'playwright', 'mockup-compare');
const mockup = (file: string, hash: string) => pathToFileURL(path.join(repo, 'mockup', file)).href + '#' + hash;

const pairs: { name: string; user: string; console: string; mockup: string }[] = [
  { name: 'owner-projects', user: 'owner', console: '/console/', mockup: mockup('owner.html', 'projects') },
  { name: 'owner-project', user: 'owner', console: '/console/projects/lantern', mockup: mockup('owner.html', 'project') },
  { name: 'owner-account', user: 'owner', console: '/console/account', mockup: mockup('owner.html', 'account') },
  { name: 'owner-organization', user: 'owner', console: '/console/organizations/harbor', mockup: mockup('owner.html', 'organization') },
  { name: 'admin-projects', user: 'admin', console: '/console/admin/projects', mockup: mockup('admin.html', 'projects') },
  { name: 'admin-users', user: 'admin', console: '/console/admin/users', mockup: mockup('admin.html', 'users') },
  { name: 'admin-audit', user: 'admin', console: '/console/admin/audit', mockup: mockup('admin.html', 'audit') },
  { name: 'admin-status', user: 'admin', console: '/console/admin/status', mockup: mockup('admin.html', 'health') },
  { name: 'admin-quotas', user: 'admin', console: '/console/admin/quotas', mockup: mockup('admin.html', 'quotas') },
  { name: 'orgowner-usage', user: 'orgowner', console: '/console/organizations/harbor', mockup: mockup('owner.html', 'usage') },
];

let fixtures: Fixtures;

test.skip(!process.env.APP2IT_E2E_MOCKUP_SCREENSHOTS, 'set APP2IT_E2E_MOCKUP_SCREENSHOTS=1 to capture comparison screenshots');

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

for (const width of [1440, 390]) {
  test(`console and mockup screenshots at ${width}px`, async ({ page }) => {
    test.setTimeout(180_000);
    await page.setViewportSize({ width, height: 900 });
    let user = '';
    for (const pair of pairs) {
      if (pair.user !== user) { await signIn(page, fixtures, pair.user); user = pair.user; }
      await page.goto(pair.console);
      await expect(page.locator('main h1').first()).toBeVisible();
      await page.screenshot({ path: path.join(shots, `${width}-${pair.name}-console.png`) });
      await page.goto(pair.mockup);
      await page.waitForLoadState('load');
      await page.screenshot({ path: path.join(shots, `${width}-${pair.name}-mockup.png`) });
      await page.goto('/console/');
    }
  });
}
