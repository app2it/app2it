import { expect, test } from '@playwright/test';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

test('missing hashed asset is not HTML', async ({ request }) => {
  const response = await request.get('/console/assets/missing-hashed-file.js');
  expect(response.status()).toBe(404);
  expect(response.headers()['content-type'] ?? '').not.toContain('text/html');
  const body = (await response.text()).toLowerCase();
  expect(body).not.toContain('<!doctype');
  expect(body).not.toContain('<html');
});

test('owner signs in, sees one organization, and reloads a project', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  await expect(page.getByRole('combobox', { name: 'Organization' })).toHaveCount(0);
  await expect(page.getByRole('navigation', { name: 'Breadcrumb' })).toContainText('Harbor');
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Vault' })).toHaveCount(0);
  await page.getByRole('searchbox', { name: 'Search projects' }).fill('vault');
  await expect(page.getByRole('heading', { name: 'No matching projects' })).toBeVisible();
  await page.getByRole('searchbox', { name: 'Search projects' }).fill('lantern');
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(page.getByText('Absolute deadline')).toBeVisible();
  await expect(page.getByText('Idle deadline')).toBeVisible();
  await page.goto('/console/projects/lantern');
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Lantern' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'No deployments yet' })).toBeVisible();
  await page.goto('/console/projects/lantern/environment');
  await page.reload();
  await expect(page.getByRole('heading', { name: 'No environment variables' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Environment', exact: true }).first()).toHaveAttribute('aria-current', 'page');
});

test('console links and Back change pages without reloading or rechecking the session', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  const sessionChecks: string[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/auth/browser/session')) sessionChecks.push(request.url());
  });
  await page.evaluate(() => { (window as unknown as { app2itMarker: number }).app2itMarker = 1; });
  const marker = () => page.evaluate(() => (window as unknown as { app2itMarker?: number }).app2itMarker);

  await page.getByRole('link', { name: 'Organizations' }).click();
  await expect(page).toHaveURL(/\/console\/organizations$/);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(page.getByText('Absolute deadline')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Account' })).toHaveAttribute('aria-current', 'page');
  await page.getByRole('link', { name: 'Projects', exact: true }).click();
  await page.getByRole('link', { name: 'Lantern' }).click();
  await expect(page.getByRole('heading', { name: 'Lantern' })).toBeVisible();
  await expect(page.locator('main')).toBeFocused();
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'Projects', exact: true, level: 1 })).toBeVisible();

  expect(await marker()).toBe(1);
  expect(sessionChecks).toEqual([]);
  await expect(page.getByText('Checking your session')).toHaveCount(0);
});

test('viewer can open a granted project and cannot see a hidden one or admin data', async ({ page }) => {
  const adminCalls: string[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/api/admin/projects')) adminCalls.push(request.url());
  });
  await signIn(page, fixtures, 'viewer');
  await page.goto('/console/projects/lantern');
  await expect(page.getByRole('heading', { name: 'Lantern' })).toBeVisible();
  await expect(page.getByRole('button', { name: /delete|deploy|save|destroy|promote|rollback/i })).toHaveCount(0);
  await page.goto('/console/projects/vault');
  await expect(page.getByRole('heading', { name: 'Not found' })).toBeVisible();
  await page.goto('/console/admin/projects');
  await expect(page.getByRole('heading', { name: 'Access denied' })).toBeVisible();
  expect(adminCalls).toEqual([]);
});

test('builder and maintainer can read Lantern only', async ({ page }) => {
  for (const user of ['builder', 'maintainer']) {
    await signIn(page, fixtures, user);
    await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
    await expect(page.getByRole('link', { name: 'Vault' })).toHaveCount(0);
    await page.goto('/console/projects/lantern');
    await expect(page.getByRole('heading', { name: 'Lantern' })).toBeVisible();
  }
});

test('organization owner sees every project in that organization', async ({ page }) => {
  await signIn(page, fixtures, 'orgowner');
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Vault' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Dock' })).toHaveCount(0);
});

test('a member of two organizations only sees the selected organization', async ({ page }) => {
  await signIn(page, fixtures, 'member');
  await expect(page.getByRole('combobox', { name: 'Organization' })).toBeVisible();
  await page.getByLabel('Organization').selectOption({ label: 'Harbor' });
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Dock' })).toHaveCount(0);
  await page.getByLabel('Organization').selectOption({ label: 'Pier' });
  await expect(page.getByRole('heading', { name: 'No projects yet' })).toBeVisible();
});

test('platform admin sees every project and can open another organization', async ({ page }) => {
  await signIn(page, fixtures, 'admin');
  await page.goto('/console/admin/projects');
  await expect(page.getByRole('heading', { name: 'All projects' })).toBeVisible();
  for (const name of ['Lantern', 'Vault', 'Dock']) {
    await expect(page.getByRole('link', { name })).toBeVisible();
  }
  await expect(page.getByRole('combobox', { name: 'Organization' })).toBeVisible();
  await page.getByRole('link', { name: 'Dock' }).click();
  await expect(page.getByRole('heading', { name: 'Dock' })).toBeVisible();

  // Its live app has a package that turned out to be vulnerable after the deploy.
  const problems = page.getByRole('region', { name: 'The live app has packages with serious problems' });
  await expect(problems).toContainText('minimist 1.2.0 has a critical vulnerability');
  await expect(problems).toContainText('Update to 1.2.6 or later.');
  await page.goto('/console/admin/apps');
  await expect(page.getByRole('row', { name: /Dock/ })).toContainText('minimist 1.2.0 has a critical vulnerability');
});

test('an owner creates a project and sees its Git push instructions', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  await page.getByRole('button', { name: 'Create project' }).click();
  const form = page.getByRole('form', { name: 'Create a project' });
  await form.getByLabel('Project name').fill('Signal');
  await form.getByRole('button', { name: 'Create project' }).click();
  await expect(page.getByRole('heading', { name: 'Signal' })).toBeVisible();
  await expect(page.getByText('git push app2it main')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'No deployments yet' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Deploy', exact: true })).toBeVisible();
  await page.getByRole('navigation', { name: 'Project sections' }).getByRole('link', { name: 'Environment' }).click();
  await expect(page.getByRole('heading', { name: 'No environment variables' })).toBeVisible();
});

test('reads do not renew activity and a real interaction does', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  const before = await sessionDeadlines(page);
  await page.request.get('/api/projects');
  await page.request.get('/auth/browser/session');
  const polled = await sessionDeadlines(page);
  expect(polled.idle).toBe(before.idle);
  expect(polled.absolute).toBe(before.absolute);
  const activity = page.waitForResponse(
    (response) => response.url().includes('/auth/browser/activity') && response.request().method() === 'POST',
  );
  await page.getByRole('heading', { name: 'Projects', level: 1 }).click();
  const response = await activity;
  expect(response.ok()).toBeTruthy();
  const renewed = await response.json();
  expect(renewed.idle_expires_at).not.toBe(before.idle);
  expect(renewed.expires_at).toBe(before.absolute);
});

test('idle and absolute expiry clear private data and keep the return path', async ({ page }) => {
  await signIn(page, fixtures, 'expire');
  for (const mode of ['idle', 'absolute']) {
    await page.goto('/console/projects/buoy');
    await expect(page.getByRole('heading', { name: 'Buoy' })).toBeVisible();
    const expired = await page.request.post('/_test/expire', { data: { email: fixtures.users.expire.email, mode } });
    expect(expired.ok()).toBeTruthy();
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Sign in to app2it' })).toBeVisible();
    await expect(page.getByText('Buoy')).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Sign in with SSO' })).toHaveAttribute(
      'href',
      /return_to=%2Fconsole%2Fprojects%2Fbuoy/,
    );
    if (mode === 'idle') await signIn(page, fixtures, 'expire');
  }
});

test('logout revokes the browser cookie and leaves the CLI token working', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  const cookies = await page.context().cookies();
  const session = cookies.find((cookie) => cookie.name === 'app2it_browser_session');
  expect(session).toBeTruthy();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in to app2it' })).toBeVisible();
  await expect(page.getByText('Lantern')).toHaveCount(0);
  await page.context().clearCookies();
  await page.context().addCookies([session!]);
  const denied = await page.request.get('/api/projects');
  expect(denied.status()).toBe(401);
  await page.context().clearCookies();
  const cli = await page.request.get('/api/projects', {
    headers: { Authorization: `Bearer ${fixtures.cli_token}` },
  });
  expect(cli.ok()).toBeTruthy();
  const body = await cli.json();
  expect(JSON.stringify(body)).toContain('lantern');
});

test('a signed-in browser cannot mutate without the CSRF token and its own origin', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  const origin = new URL(page.url()).origin;
  const session = await page.request.get('/auth/browser/session');
  expect(session.ok()).toBeTruthy();
  const { csrf_token: csrf } = (await session.json()) as { csrf_token: string };
  const create = (headers: Record<string, string>) =>
    page.request.post('/api/projects', { headers, data: { name: 'Forged', org: 'harbor' } });

  expect((await create({ Origin: origin })).status()).toBe(403);
  expect((await create({ Origin: origin, 'X-App2it-CSRF': 'wrong' })).status()).toBe(403);
  expect((await create({ Origin: 'https://attacker.example', 'X-App2it-CSRF': csrf })).status()).toBe(403);
  expect((await create({ 'X-App2it-CSRF': csrf })).status()).toBe(403);
  const both = await create({ Origin: origin, 'X-App2it-CSRF': csrf, Authorization: `Bearer ${fixtures.cli_token}` });
  expect(both.status()).toBe(400);

  const projects = await page.request.get('/api/projects');
  expect(JSON.stringify(await projects.json())).not.toContain('Forged');
  const renewed = await page.request.post('/auth/browser/activity', { headers: { Origin: origin, 'X-App2it-CSRF': csrf } });
  expect(renewed.ok()).toBeTruthy();
});

test('disabling the signed-in user shows the disabled state', async ({ page }) => {
  await signIn(page, fixtures, 'retire');
  await expect(page.getByRole('link', { name: 'Skiff' })).toBeVisible();
  const disabled = await page.request.post('/_test/disable', { data: { email: fixtures.users.retire.email } });
  expect(disabled.status()).toBe(204);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Account disabled' })).toBeVisible();
  await expect(page.getByText('Skiff')).toHaveCount(0);
});

test('owner creates a project, deploys a commit, reads logs, promotes a no-traffic release, and rolls back', async ({ page }) => {
  test.setTimeout(120_000);
  const live = 'a'.repeat(40);
  const waiting = 'b'.repeat(40);
  await signIn(page, fixtures, 'owner');
  await page.getByRole('button', { name: 'Create project' }).click();
  const created = page.getByRole('form', { name: 'Create a project' });
  await created.getByLabel('Project name').fill('Voyage');
  await created.getByRole('button', { name: 'Create project' }).click();
  await expect(page.getByRole('heading', { name: 'Voyage' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'No deployments yet' })).toBeVisible();
  const section = (name: string) => page.getByRole('navigation', { name: 'Project sections' }).getByRole('link', { name, exact: true }).click();
  await section('Database');
  await expect(page.getByText('This installation does not provision databases.')).toBeVisible();
  await section('Settings');
  await expect(page.getByText('This installation has no GitHub App configured.')).toBeVisible();
  await section('Previews');
  await expect(page.getByText('Private links are not available on this installation.')).toBeVisible();
  await section('Jobs');
  await expect(page.getByText('This installation does not run jobs.')).toBeVisible();
  for (const name of ['Create database', 'Destroy database', 'Connect GitHub', 'Create preview link']) {
    await expect(page.getByRole('button', { name, exact: true })).toHaveCount(0);
  }
  await expect(page.getByRole('button', { name: /run job/i })).toHaveCount(0);

  await section('Deployments');
  const deploy = page.getByRole('form', { name: 'Deploy a commit' });
  await deploy.getByLabel('Commit').fill(live);
  await deploy.getByRole('button', { name: 'Deploy', exact: true }).click();
  await page.getByRole('link', { name: 'aaaaaaa' }).click();
  await expect(page.getByRole('heading', { name: 'Build log' })).toBeVisible();
  await expect(page.getByText('build ok', { exact: true })).toBeVisible();
  await expect(page.getByText('listening on 8080')).toBeVisible();
  await section('Deployments');

  await deploy.getByLabel('Commit').fill(waiting);
  await deploy.getByRole('checkbox', { name: 'No traffic' }).check();
  await deploy.getByRole('button', { name: 'Deploy', exact: true }).click();
  await expect(page.getByRole('link', { name: 'bbbbbbb' })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'No traffic', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Promote', exact: true }).click();
  const promote = page.getByRole('dialog', { name: 'Promote voyage' });
  await expect(promote).toContainText('bbbbbbb');
  await promote.getByRole('button', { name: 'Promote voyage', exact: true }).click();
  await expect(page.getByRole('cell', { name: 'promote' })).toBeVisible();

  await page.getByRole('button', { name: 'Roll back', exact: true }).click();
  const rollback = page.getByRole('dialog', { name: 'Roll back voyage' });
  await rollback.getByRole('button', { name: 'Roll back voyage', exact: true }).click();
  await expect(page.getByRole('cell', { name: 'rollback' })).toBeVisible();
  await section('Overview');
  await expect(page.getByText('Automatic deploys are paused.')).toBeVisible();

  await section('Logs');
  await expect(page.getByRole('heading', { name: 'Build log' })).toBeVisible();

  await page.goto('/console/projects/voyage/usage?range=24h');
  const rangeNav = page.getByRole('navigation', { name: 'Usage range' });
  await expect(rangeNav).toBeVisible();
  await expect(page.getByText('Requests', { exact: true })).toBeVisible();
  await expect(page.getByRole('table', { name: 'Requests per hour' })).toBeAttached();
  await expect(page.getByText('Estimated cost', { exact: true })).toBeVisible();
  await rangeNav.getByRole('link', { name: 'Last 7 days' }).click();
  await expect(page).toHaveURL(/range=7d/);
  await expect(rangeNav.getByRole('link', { name: 'Last 7 days' })).toHaveAttribute('aria-current', 'page');
  await expect(page.getByRole('table', { name: 'Requests per 6 hours' })).toBeAttached();

  await section('Environment');
  const env = page.getByRole('form', { name: 'Environment variable' });
  await env.getByLabel('Key').fill('PUBLIC_URL');
  await env.getByLabel('Value').fill('https://voyage.example');
  await env.getByRole('button', { name: 'Save variable', exact: true }).click();
  await expect(page.getByText('https://voyage.example')).toBeVisible();
  await env.getByLabel('Key').fill('SECRET_TOKEN');
  await env.getByLabel('Value').fill('super-secret-value');
  await env.getByRole('checkbox', { name: 'Secret' }).check();
  await env.getByRole('button', { name: 'Save variable', exact: true }).click();
  await expect(page.getByText('SECRET_TOKEN')).toBeVisible();
  await expect(page.getByText('super-secret-value')).toHaveCount(0);
  await expect(page.getByText('Hidden', { exact: true })).toBeVisible();

  await section('Settings');
  const settings = page.getByRole('form', { name: 'Project settings' });
  await expect(settings.getByRole('checkbox', { name: 'Pause automatic deploys' })).toBeChecked();
  await settings.getByRole('checkbox', { name: 'Verify first' }).check();
  await settings.getByRole('button', { name: 'Save settings', exact: true }).click();
  await expect(page.getByRole('checkbox', { name: 'Verify first' })).toBeChecked();
  await expect(page.getByRole('checkbox', { name: 'Pause automatic deploys' })).toBeChecked();

  // The overview lists these actions newest first, without secret values.
  await section('Overview');
  const activity = page.getByRole('region', { name: 'Recent activity' }).getByRole('listitem');
  await expect(activity.first()).toContainText('Settings changed');
  await expect(activity.nth(1)).toContainText('Environment changed');
  await expect(activity.nth(1)).toContainText('SECRET_TOKEN');
  await expect(page.getByRole('region', { name: 'Recent activity' })).toContainText('Rolled back');
  await expect(page.getByRole('region', { name: 'Recent activity' })).toContainText('owner@app2it.test');
  await expect(page.getByText('super-secret-value')).toHaveCount(0);
});

test('organization owner grants a team and a SCIM membership is read-only', async ({ page }) => {
  test.setTimeout(90_000);
  await signIn(page, fixtures, 'orgowner');
  await page.goto('/console/organizations/harbor');
  await expect(page.getByRole('heading', { name: 'Harbor' })).toBeVisible();
  const directory = page.getByRole('region', { name: 'Directory' });
  await expect(directory).toContainText('Managed by your identity provider');
  await expect(directory).toContainText('viewer@app2it.test');
  await expect(directory.getByRole('button', {name: /^Remove /})).toHaveCount(0);
  await expect(directory.getByRole('textbox')).toHaveCount(0);
  await page.getByLabel('Team name').fill('Pilots');
  await page.getByLabel('Team slug').fill('pilots');
  await page.getByRole('button', { name: 'Create team', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Pilots' })).toBeVisible();
  await page.goto('/console/projects/lantern/access');
  const grant = page.getByRole('form', { name: 'Grant project access' });
  await grant.getByLabel('Team').selectOption({ label: 'Pilots' });
  await grant.getByLabel('Role').selectOption('builder');
  await grant.getByRole('button', { name: 'Grant access', exact: true }).click();
  await expect(page.getByText('pilots · builder')).toBeVisible();
  await page.reload();
  await expect(page.getByText('pilots · builder')).toBeVisible();
});

test('a personal token and a service-account token are shown once', async ({ page }) => {
  test.setTimeout(90_000);
  await signIn(page, fixtures, 'owner');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Token name').fill('laptop');
  await page.getByRole('button', { name: 'Create token', exact: true }).click();
  const personal = page.getByRole('region', { name: 'New token secret' });
  await expect(personal).toContainText('This token secret is shown once.');
  const personalSecret = (await personal.locator('pre').innerText()).trim();
  expect(personalSecret.length).toBeGreaterThan(16);
  await page.reload();
  await expect(page.getByRole('listitem').filter({ hasText: 'laptop' })).toBeVisible();
  await expect(page.getByText(personalSecret)).toHaveCount(0);
  const tokens = await page.request.get('/api/tokens');
  expect(tokens.ok()).toBeTruthy();
  expect(await tokens.text()).not.toContain(personalSecret);

  await signIn(page, fixtures, 'orgowner');
  await page.goto('/console/organizations/harbor');
  await page.getByLabel('Service account name').fill('ci-harbor');
  await page.getByRole('button', { name: 'Create service account', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'ci-harbor' })).toBeVisible();
  await page.getByRole('button', { name: 'Issue token', exact: true }).click();
  const service = page.getByRole('region', { name: 'New token secret' });
  const serviceSecret = (await service.locator('pre').innerText()).trim();
  expect(serviceSecret.length).toBeGreaterThan(16);
  await page.reload();
  await expect(page.getByRole('heading', { name: 'ci-harbor' })).toBeVisible();
  await expect(page.getByText(serviceSecret)).toHaveCount(0);
  const accounts = await page.request.get('/api/orgs/harbor/service-accounts');
  expect(accounts.ok()).toBeTruthy();
  expect(await accounts.text()).not.toContain(serviceSecret);
});

test('platform admin reviews operations and transfers a project', async ({ page }) => {
  test.setTimeout(90_000);
  await signIn(page, fixtures, 'admin');
  await page.goto('/console/admin/users');
  await expect(page.getByRole('heading', { name: 'Users', exact: true })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'owner@app2it.test', exact: true })).toBeVisible();
  await expect(page.getByRole('row', { name: /owner@app2it\.test/ }).getByRole('cell').first()).toHaveText('Owner');
  await page.getByRole('button', { name: 'Erase former@app2it.test' }).click();
  const erase = page.getByRole('dialog', { name: 'Erase former@app2it.test' });
  await expect(erase.getByRole('button', { name: 'Erase for good' })).toBeDisabled();
  await erase.getByLabel(/to confirm/).fill('former@app2it.test');
  await erase.getByRole('button', { name: 'Erase for good' }).click();
  await expect(page.getByRole('row', { name: /erased user \(usr_former\)/ })).toBeVisible();
  await expect(page.getByText('former@app2it.test')).toHaveCount(0);
  await page.goto('/console/admin/projects');
  await expect(page.getByRole('heading', { name: 'All projects' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Lantern' })).toBeVisible();
  await page.getByRole('button', { name: 'Transfer Skiff', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Transfer Skiff' });
  await expect(dialog.getByRole('button', { name: 'Transfer Skiff', exact: true })).toBeDisabled();
  await dialog.getByLabel('New owner email').fill(fixtures.users.owner.email);
  await dialog.getByRole('button', { name: 'Transfer Skiff', exact: true }).click();
  await expect(page.getByRole('row', { name: /Skiff/ })).toContainText(fixtures.users.owner.email);
  await page.goto('/console/admin/audit');
  await expect(page.getByRole('heading', { name: 'Audit' })).toBeVisible();
  await expect(page.getByText('project.transfer')).toBeVisible();
  await page.goto('/console/admin/activity');
  await expect(page.getByText('No builds are waiting.')).toBeVisible();
  await expect(page.getByText('No failed deployments.')).toBeVisible();
  await page.goto('/console/admin/status');
  await expect(page.getByRole('heading', { name: 'Platform status', level: 1 })).toBeVisible();
  const observations = page.getByRole('table', { name: 'Component observations' });
  await expect(observations.getByRole('row', { name: /Metadata database/ })).toContainText('Healthy');
  await expect(page.getByText('All components healthy.')).toBeVisible();
  await expect(page.getByText('Not configured').first()).toBeVisible();
  expect((await page.request.get('/readyz')).status()).toBe(200);
  await page.goto('/console/admin/usage');
  await expect(page.getByRole('heading', { name: 'Usage', level: 1 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Needs attention' })).toBeVisible();
  await expect(page.getByRole('table', { name: 'Projects', exact: true })).toBeVisible();
  await expect(page.getByRole('table', { name: 'By organization' })).toBeVisible();
  expect((await page.request.get('/api/admin/quotas')).status()).toBe(200);
  await page.goto('/console/admin/quotas');
  await expect(page.getByRole('heading', { name: 'Quota ceilings', level: 1 })).toBeVisible();
});

test('a non-admin is denied platform administration', async ({ page }) => {
  const adminCalls: string[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/api/admin/')) adminCalls.push(request.url());
  });
  await signIn(page, fixtures, 'viewer');
  for (const path of ['users', 'audit', 'activity', 'status', 'projects', 'quotas']) {
    await page.goto(`/console/admin/${path}`);
    await expect(page.getByRole('heading', { name: 'Access denied' })).toBeVisible();
  }
  await expect(page.getByRole('link', { name: 'Quota ceilings' })).toHaveCount(0);
  expect((await page.request.get('/api/admin/quotas')).status()).toBe(403);
  await expect(page.getByRole('link', { name: 'Users' })).toHaveCount(0);
  expect(adminCalls).toEqual([]);
});

async function sessionDeadlines(page: import('@playwright/test').Page): Promise<{ idle: string; absolute: string }> {
  const response = await page.request.get('/auth/browser/session');
  expect(response.ok()).toBeTruthy();
  const body = await response.json();
  return { idle: body.idle_expires_at, absolute: body.expires_at };
}

test('owner publishes a page, sees why a bad file was refused, and restores a version', async ({ page }) => {
  await signIn(page, fixtures, 'owner');
  const html = (text: string) => ({ name: 'Trip Plan.html', mimeType: 'text/html', buffer: Buffer.from(text) });
  await page.getByRole('button', { name: 'New page' }).click();
  const form = page.getByRole('form', { name: 'New page' });
  await form.getByLabel('HTML file').setInputFiles(html('<h1>One</h1><img src="map.png">'));
  await expect(form.getByLabel('Name')).toHaveValue('trip-plan');
  await expect(form.getByText('starts with trip-plan-pg.')).toBeVisible();
  // This server can't check who opens a page, so it refuses a private one.
  await form.getByRole('button', { name: 'Publish page' }).click();
  await expect(form.getByRole('alert')).toContainText('publish it as public');
  await form.getByLabel('Anyone with the link can open it').check();
  await form.getByRole('button', { name: 'Publish page' }).click();
  await expect(page.getByRole('heading', { name: 'trip-plan', level: 1 })).toBeVisible();
  await expect(page.getByText('This address is new.')).toBeVisible();
  const sections = page.getByRole('navigation', { name: 'trip-plan-pg' });
  await expect(sections.getByRole('link')).toHaveText(['Overview', 'Versions', 'Access']);

  const update = page.getByRole('form', { name: 'Publish a new version' });
  await update.getByLabel('HTML file').setInputFiles(html('<h1>Two</h1>'));
  await update.getByRole('button', { name: 'Publish new version' }).click();
  await expect(page.getByText('Earlier version')).toHaveCount(1);
  await update.getByLabel('HTML file').setInputFiles(html('not a page'));
  await update.getByRole('button', { name: 'Publish new version' }).click();
  await expect(update.getByRole('alert')).toContainText("doesn't look like HTML");

  await sections.getByRole('link', { name: 'Versions' }).click();
  await expect(page.getByRole('row').nth(1)).toContainText('Not published');
  await expect(page.getByRole('row').nth(1)).toContainText("doesn't look like HTML");
  await page.getByRole('button', { name: /^Restore the version/ }).click();
  await page.getByRole('button', { name: 'Restore version' }).click();
  await expect(page.getByRole('row').nth(1)).toContainText('Restored');
  await page.getByRole('row').nth(4).getByRole('link').click();
  await expect(page.getByRole('heading', { name: 'Report' })).toBeVisible();
  await expect(page.getByText(/aren't included: map\.png/)).toBeVisible();
});

test('owner puts an app in maintenance, disables it, and brings it back', async ({ page }, info) => {
  await signIn(page, fixtures, 'owner');
  await page.goto('/console/projects/lantern/settings');
  await page.getByLabel('Reason', { exact: true }).fill('Moving to the new price list');
  await page.getByRole('button', { name: 'Start maintenance' }).click();
  await expect(page.getByRole('region', { name: 'Maintenance' })).toContainText('Moving to the new price list');
  await page.getByLabel('Reason for disabling').fill('Under review');
  await page.getByRole('button', { name: 'Disable app…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Yes, disable app' }).click();
  await expect(page.getByRole('region', { name: 'Disabled app' })).toContainText('Under review');
  await page.screenshot({ path: info.outputPath('out-of-service.png'), fullPage: true });
  await page.goto('/console/projects/lantern');
  await expect(page.getByText('Maintenance started')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Deploy', exact: true })).toHaveCount(0);
  await page.goto('/console/projects/lantern/settings');
  await page.getByRole('button', { name: 'Enable app' }).click();
  await expect(page.getByRole('region', { name: 'Disabled app' })).toHaveCount(0);
  await page.getByRole('button', { name: 'End maintenance' }).click();
  await expect(page.getByRole('region', { name: 'Maintenance' })).toHaveCount(0);
  await page.screenshot({ path: info.outputPath('in-service.png'), fullPage: true });
});
