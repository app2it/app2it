import { expect, test } from '@playwright/test';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

// Quotas (DECISIONS.md D78-D81). Journeys share one server, so every limit a
// test changes is put back before it ends.

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

test('an organization owner gives a member their own project limit and creation stops there', async ({ page }) => {
  const owner = fixtures.users.owner.email;
  await signIn(page, fixtures, 'orgowner');
  await page.goto('/console/organizations/harbor');
  const card = page.getByRole('region', { name: 'Usage & limits' });
  await expect(card).toBeVisible();
  await expect(card.getByRole('row', { name: /Projects in the organization/ })).toContainText('100');
  await expect(card.getByRole('heading', { name: 'Ceilings (platform admins)' })).toHaveCount(0);

  // A per-member limit cannot be unlimited; the form says so before sending.
  await card.getByLabel('Projects each member may own').fill('unlimited');
  await card.getByRole('button', { name: 'Save limits' }).click();
  await expect(card.getByRole('alert')).toContainText('cannot be unlimited');
  await card.getByLabel('Projects each member may own').fill('');

  const ownLimit = card.getByRole('form', { name: `Own limit for ${owner}` });
  await ownLimit.getByRole('textbox').fill('0');
  await ownLimit.getByRole('button', { name: 'Set' }).click();
  await expect(card.getByRole('row', { name: new RegExp('^' + owner.replace(/[.]/g, '\\.')) })).toContainText('0');

  try {
    await signIn(page, fixtures, 'owner');
    await page.getByRole('button', { name: 'Create project' }).click();
    const form = page.getByRole('form', { name: 'Create a project' });
    await form.getByLabel('Project name').fill('Over Limit');
    await form.getByRole('button', { name: 'Create project' }).click();
    await expect(form.getByRole('alert')).toContainText('allowed projects');
    await expect(page.getByRole('link', { name: 'Over Limit' })).toHaveCount(0);
  } finally {
    await signIn(page, fixtures, 'orgowner');
    await page.goto('/console/organizations/harbor');
    await page.getByRole('form', { name: `Own limit for ${owner}` }).getByRole('button', { name: 'Clear' }).click();
    await expect(page.getByRole('form', { name: `Own limit for ${owner}` }).getByRole('button', { name: 'Clear' })).toHaveCount(0);
  }
});

test('a plain member does not see organization quotas', async ({ page }) => {
  await signIn(page, fixtures, 'member');
  await page.goto('/console/organizations/harbor');
  await expect(page.getByRole('heading', { name: 'Harbor', level: 1 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Members' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Usage & limits' })).toHaveCount(0);
});

test('a platform admin reviews the installation defaults and an organization ceiling', async ({ page }) => {
  await signIn(page, fixtures, 'admin');
  await page.getByRole('link', { name: 'Quota ceilings' }).click();
  await expect(page.getByRole('heading', { name: 'Quota ceilings', level: 1 })).toBeVisible();
  const defaults = page.getByRole('form', { name: 'Installation defaults' });
  await expect(defaults.getByLabel('Projects in the organization')).toHaveValue('100');
  await expect(defaults.getByLabel('Projects each member may own')).toHaveValue('10');
  await expect(defaults.getByLabel('Builds running at once')).toHaveValue('5');
  await expect(defaults.getByLabel('Builds at once per project')).toHaveValue('2');
  await expect(page.getByRole('row', { name: /Harbor/ })).toContainText('of 100');

  // A ceiling below an owner limit is what the organization gets.
  await page.getByRole('link', { name: 'Harbor' }).click();
  const card = page.getByRole('region', { name: 'Usage & limits' });
  const ceilings = card.getByRole('form', { name: 'Change limits' });
  await ceilings.locator('#ceiling-org_builds').fill('3');
  await ceilings.getByRole('button', { name: 'Save limits' }).click();
  await expect(card.getByRole('row', { name: /Builds running at once/ })).toContainText('3');
  await ceilings.locator('#ceiling-org_builds').fill('');
  await ceilings.getByRole('button', { name: 'Save limits' }).click();
  await expect(card.getByRole('row', { name: /Builds running at once/ })).toContainText('5');
});
