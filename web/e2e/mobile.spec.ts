import { expect, test } from '@playwright/test';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

test('the mobile drawer traps its name, closes from the keyboard, and restores focus', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  const menu = page.getByRole('button', { name: 'Open navigation' });
  await menu.click();
  const dialog = page.getByRole('dialog', { name: 'Navigation' });
  await expect(dialog).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(menu).toBeFocused();
});
