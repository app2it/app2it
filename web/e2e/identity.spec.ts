import { expect, test, type APIRequestContext } from '@playwright/test';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

// Identity & provisioning (DECISIONS.md D82): SCIM tokens are managed in the
// console, expire as chosen, and overlap for 24 hours on rotation.

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

async function scimStatus(request: APIRequestContext, token: string) {
  const response = await request.get('/scim/v2/Users', { headers: { Authorization: `Bearer ${token}` } });
  return response.status();
}

test('a platform admin creates, rotates and revokes SCIM tokens in the console', async ({ page, playwright }) => {
  // A context without the browser cookie, as an identity provider would call.
  const idp = await playwright.request.newContext({ baseURL: test.info().project.use.baseURL });
  await signIn(page, fixtures, 'admin');
  await page.getByRole('link', { name: 'Identity & provisioning' }).click();
  await expect(page.getByRole('heading', { name: 'Identity & provisioning', level: 1 })).toBeVisible();

  const sso = page.getByRole('region', { name: 'Single sign-on' });
  await expect(sso).toContainText('Configured');
  await expect(sso).toContainText('/realms/appit-console');
  await expect(sso).toContainText('/auth/callback');
  await expect(sso).not.toContainText('console-test-secret');

  const scim = page.getByRole('region', { name: 'SCIM provisioning' });
  await expect(scim).toContainText('/scim/v2');
  await expect(page.getByRole('status')).toContainText('SCIM provisioning is off');

  await scim.getByLabel('Token lifetime').selectOption({ label: '30 days' });
  await scim.getByRole('button', { name: 'Create token' }).click();
  const shown = scim.getByRole('region', { name: 'New SCIM token' });
  await expect(shown).toContainText('shown only once');
  const first = (await shown.locator('pre').textContent())!.trim();
  expect(first).toMatch(/^app2it_scim_/);
  expect(await scimStatus(idp, first)).toBe(200);
  await shown.getByRole('button', { name: 'Done' }).click();
  await expect(scim.getByRole('row', { name: /app2it_scim_/ })).toHaveCount(1);
  await expect(scim.getByRole('row', { name: /app2it_scim_/ })).toContainText('Active');
  await expect(scim.getByRole('row', { name: /app2it_scim_/ })).toContainText(fixtures.users.admin.email);

  // Rotation keeps the earlier token working during the overlap.
  await scim.getByLabel('Token lifetime').selectOption({ label: 'Never expires' });
  await scim.getByRole('button', { name: 'Rotate token' }).click();
  const rotated = scim.getByRole('region', { name: 'New SCIM token' });
  await expect(rotated).toContainText('Earlier tokens keep working for 24 hours');
  const second = (await rotated.locator('pre').textContent())!.trim();
  expect(second).not.toBe(first);
  expect(await scimStatus(idp, second)).toBe(200);
  expect(await scimStatus(idp, first)).toBe(200);
  await rotated.getByRole('button', { name: 'Done' }).click();
  await expect(scim.getByRole('row', { name: /app2it_scim_/ })).toHaveCount(2);
  await expect(page.getByText(second)).toHaveCount(0);

  // Revoking stops every token at once.
  await scim.getByRole('button', { name: 'Revoke all tokens' }).click();
  const dialog = page.getByRole('dialog', { name: 'Revoke every SCIM token' });
  await dialog.getByRole('button', { name: 'Revoke all tokens' }).click();
  await expect(page.getByRole('status')).toContainText('SCIM provisioning is off');
  expect(await scimStatus(idp, first)).toBe(401);
  expect(await scimStatus(idp, second)).toBe(401);
  await idp.dispose();
});

test('a non-admin cannot open identity settings', async ({ page }) => {
  await signIn(page, fixtures, 'orgowner');
  await page.goto('/console/admin/identity');
  await expect(page.getByRole('heading', { name: 'Access denied' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Identity & provisioning' })).toHaveCount(0);
  expect((await page.request.get('/api/admin/identity')).status()).toBe(403);
});
