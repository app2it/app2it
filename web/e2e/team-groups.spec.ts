import {expect, test} from '@playwright/test';
import {loadFixtures, signIn} from './support';

test('organization owner links and unlinks a pushed group with membership changes and conflict feedback', async ({page, request}, testInfo) => {
  const fixtures = await loadFixtures(request);
  await signIn(page, fixtures, 'orgowner');
  await page.goto('/console/organizations/harbor');
  await page.getByLabel('Team name', {exact: true}).fill('SCIM Console');
  await page.getByLabel('Team slug', {exact: true}).fill('scim-console');
  await page.getByRole('button', {name: 'Create team', exact: true}).click();
  const team = page.getByRole('region', {name: 'SCIM Console', exact: true});
  await team.getByLabel('Member email').fill('developer@appit.test');
  await team.getByRole('button', {name: 'Add member', exact: true}).click();
  await expect(team).toContainText('developer@appit.test');

  await team.getByRole('button', {name: 'Link identity provider group'}).click();
  let dialog = page.getByRole('dialog', {name: 'Link a group to SCIM Console'});
  await expect(dialog.getByRole('button', {name: 'Link group', exact: true})).toBeDisabled();
  await dialog.getByLabel('Identity provider group').selectOption('scim_harbor_directory');
  await dialog.getByRole('button', {name: 'Link group', exact: true}).click();
  await expect(dialog.getByRole('alert')).toContainText('already linked to another team');
  await dialog.getByLabel('Identity provider group').selectOption('scim_console_viewers');
  await page.setViewportSize({width: 390, height: 844});
  expect(await dialog.evaluate(element => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1);
  await page.screenshot({path: testInfo.outputPath('link-group-mobile.png')});
  await dialog.getByRole('button', {name: 'Link group', exact: true}).click();
  await expect(team).toContainText('Managed by your identity provider · Console Viewers');
  await expect(team).toContainText('viewer@appit.test');
  await expect(team).not.toContainText('developer@appit.test');
  await expect(team.getByLabel('Member email')).toHaveCount(0);

  await team.getByRole('button', {name: 'Unlink group', exact: true}).click();
  dialog = page.getByRole('dialog', {name: 'Unlink group from SCIM Console'});
  await expect(dialog).toContainText('earlier manual members may regain it');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(team.getByRole('button', {name: 'Unlink group', exact: true})).toBeFocused();
  await expect(team).toContainText('Managed by your identity provider');
  await team.getByRole('button', {name: 'Unlink group', exact: true}).click();
  await page.getByRole('dialog').getByRole('button', {name: 'Unlink group', exact: true}).click();
  await expect(team).not.toContainText('Managed by your identity provider');
  await expect(team).toContainText('developer@appit.test');
  await expect(team).not.toContainText('viewer@appit.test');

  await page.route('**/api/orgs/harbor/scim-groups', route => route.fulfill({json: []}));
  await team.getByRole('button', {name: 'Link identity provider group'}).click();
  await expect(page.getByRole('dialog')).toContainText('No groups have been pushed yet');
  await expect(page.getByRole('dialog').getByRole('button', {name: 'Link group', exact: true})).toBeDisabled();
});

test('ordinary members cannot list groups or manage team links', async ({page, request}) => {
  const fixtures = await loadFixtures(request);
  await signIn(page, fixtures, 'viewer');
  const directoryRequests: string[] = [];
  page.on('request', req => { if (req.url().endsWith('/scim-groups')) directoryRequests.push(req.url()); });
  await page.goto('/console/organizations/harbor');
  await expect(page.getByRole('heading', {name: 'Teams', exact: true})).toBeVisible();
  await expect(page.getByRole('button', {name: 'Unlink group', exact: true})).toHaveCount(0);
  await expect(page.getByRole('button', {name: 'Link identity provider group'})).toHaveCount(0);
  expect(directoryRequests).toEqual([]);
  expect((await page.request.get('/api/orgs/harbor/scim-groups')).status()).toBe(403);
});
