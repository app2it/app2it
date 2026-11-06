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
  const summary = page.getByRole('region', { name: 'Usage & limits' });
  await expect(summary).toContainText('of 100');
  await summary.getByRole('link', { name: 'View limits' }).click();
  await expect(page.getByRole('heading', { name: 'Usage & limits', level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/\/console\/organizations\/harbor\/usage$/);
  await expect(page.getByRole('heading', { name: 'Usage', level: 2, exact: true })).toBeVisible();
  await expect(page.getByRole('table', { name: 'Projects', exact: true })).toBeVisible();
  const limits = page.getByRole('region', { name: 'Organization limits' });
  await expect(limits.getByRole('row', { name: /Projects in the organization/ })).toContainText('100');

  // A per-member limit cannot be unlimited; the dialog says so before sending,
  // offers no ceiling to an owner, and returns focus to its Edit button.
  const edit = limits.getByRole('button', { name: 'Edit Projects each member may own' });
  await edit.click();
  const dialog = page.getByRole('dialog', { name: 'Projects each member may own' });
  await expect(dialog.getByLabel('Ceiling (platform admins)')).toHaveCount(0);
  await dialog.getByLabel('Organization limit').fill('unlimited');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByRole('alert')).toContainText('cannot be unlimited');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(edit).toBeFocused();

  const members = page.getByRole('region', { name: 'Member limits' });
  const ownerRow = members.getByRole('row', { name: new RegExp('^' + owner.replace(/[.]/g, '\\.')) });
  await ownerRow.getByRole('button', { name: `Edit limit for ${owner}` }).click();
  const own = page.getByRole('dialog', { name: `Limit for ${owner}` });
  await own.getByLabel('Own limit').fill('0');
  await own.getByRole('button', { name: 'Save' }).click();
  await expect(ownerRow).toContainText('0Own limit');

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
    await page.goto('/console/organizations/harbor/usage');
    await page.getByRole('button', { name: `Edit limit for ${owner}` }).click();
    await page.getByRole('dialog', { name: `Limit for ${owner}` }).getByRole('button', { name: 'Use per-member limit' }).click();
    await expect(page.getByRole('row', { name: new RegExp('^' + owner.replace(/[.]/g, '\\.')) })).toContainText('Per-member limit');
  }
});

test('a plain member does not see organization quotas', async ({ page }) => {
  await signIn(page, fixtures, 'member');
  await page.goto('/console/organizations/harbor');
  await expect(page.getByRole('heading', { name: 'Harbor', level: 1 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Members' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Usage & limits' })).toHaveCount(0);
  await page.goto('/console/organizations/harbor/usage');
  await expect(page.getByText('Only organization owners and platform administrators see usage and limits.')).toBeVisible();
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
  await page.getByRole('region', { name: 'Usage & limits' }).getByRole('link', { name: 'View limits' }).click();
  const row = page.getByRole('region', { name: 'Organization limits' }).getByRole('row', { name: /Builds running at once/ });
  await row.getByRole('button', { name: 'Edit Builds running at once' }).click();
  let dialog = page.getByRole('dialog', { name: 'Builds running at once' });
  await dialog.getByLabel('Ceiling (platform admins)').fill('3');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(row).toContainText('3');
  await expect(row).not.toContainText('5');
  await row.getByRole('button', { name: 'Edit Builds running at once' }).click();
  dialog = page.getByRole('dialog', { name: 'Builds running at once' });
  await dialog.getByLabel('Ceiling (platform admins)').fill('');
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(row).toContainText('5');
});
