import { expect, test } from '@playwright/test';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

test('the signed-in console does not overflow the page at 320, 390, 768, and 1440', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page, fixtures, 'owner');
  const paths = ['/console/', '/console/projects/lantern', '/console/account', '/console/cli', '/console/organizations'];
  for (const width of [320, 390, 768, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    for (const path of paths) {
      await page.goto(path);
      await expect(page.locator('h1').first()).toBeVisible();
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
      expect(overflow, `${path} at ${width}px`).toBeLessThanOrEqual(1);
    }
    await page.goto('/console/');
    if (width <= 390) await expect(page.getByRole('button', { name: 'Open navigation' })).toBeVisible();
    else await expect(page.getByRole('link', { name: 'Projects' })).toBeVisible();
  }
});
