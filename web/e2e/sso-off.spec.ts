import { expect, test } from '@playwright/test';
import { failOnPageError } from './support';

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

test('SSO off explains setup and offers no password or token form', async ({ page }) => {
  await page.goto('/console/');
  await expect(page.getByRole('heading', { name: 'Browser sign-in is not configured' })).toBeVisible();
  await expect(page.getByText('app2it login --help')).toBeVisible();
  await expect(page.getByLabel(/password/i)).toHaveCount(0);
  await expect(page.getByLabel(/token/i)).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Sign in with SSO' })).toHaveCount(0);
});
