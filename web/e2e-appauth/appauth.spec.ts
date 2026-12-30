import { createHmac } from 'node:crypto';
import { expect, test, type APIRequestContext, type Page, type Request } from '@playwright/test';

const app = (label: string, path = '/') => `http://${label}.app2it.localhost:4191${path}`;
const api = 'http://api.app2it.localhost:4193';
const controlPlane = 'http://127.0.0.1:4193';
const fixtureApp = 'http://127.0.0.1:4192';
// Tokens live 60 s and renew in their last 20 (playwright.appauth.config.ts).
const intoRenewal = 42_000;
const pastExpiry = 62_000;

type Fixtures = { password: string; users: Record<string, { username: string; email: string }> };
let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await (await request.get(`${api}/_test/fixtures`)).json();
});

// open loads an app page, signing in at Keycloak as user if asked to.
async function open(page: Page, label: string, user?: string, path = '/') {
  await page.goto(app(label, path));
  const form = page.getByRole('textbox', { name: /username/i });
  const done = page.locator('#result').or(page.getByRole('heading', { name: /no access|sign-in expired|signed out/i }));
  await expect(form.or(done)).toBeVisible();
  if (user && (await form.isVisible())) {
    await form.fill(fixtures.users[user].username);
    await page.getByRole('textbox', { name: /^password$/i }).fill(fixtures.password);
    await page.getByRole('button', { name: /sign in/i }).click();
    await expect(done).toBeVisible();
  }
}
async function result(page: Page) {
  return JSON.parse((await page.locator('#result').textContent()) ?? '{}');
}
async function authCookie(page: Page, label: string) {
  return (await page.context().cookies(app(label))).find((c) => c.name === '__Host-app2it-auth')?.value;
}
// edgeAssertion is an X-App2it-Edge value for host at unix time ts, made with
// the test server's seal key as pkg/router/edge.js makes it.
async function edgeAssertion(request: APIRequestContext, host: string, ts: number) {
  const key = (await (await request.get(`${controlPlane}/_test/routes`)).json())._authkey as string;
  return `${ts}.${createHmac('sha256', key).update(`${host}|${ts}`).digest('base64url')}`;
}
// forgedIdentity is shaped like an identity token for shop, with the real
// key id, but its signature is not app2it's.
async function forgedIdentity(request: APIRequestContext) {
  const kid = (await (await request.get(`${controlPlane}/.well-known/app2it/jwks.json`)).json()).keys[0].kid;
  const part = (v: object) => Buffer.from(JSON.stringify(v)).toString('base64url');
  const now = Math.floor(Date.now() / 1000);
  return [
    part({ alg: 'ES256', typ: 'app2it-id+jwt', kid }),
    part({ v: 1, iss: api, aud: 'app2it:project:prj_shop', host: 'shop.app2it.localhost', sub: 'usr_mallory', email: 'mallory@example.test', name: 'Mallory', roles: ['admin'], iat: now, exp: now + 60 }),
    Buffer.alloc(64, 1).toString('base64url'),
  ].join('.');
}
function setCookies(headers: { name: string; value: string }[]) {
  return headers.filter((h) => h.name.toLowerCase() === 'set-cookie').map((h) => h.value);
}
function visits(page: Page): string[] {
  const seen: string[] = [];
  page.on('request', (r) => seen.push(new URL(r.url()).pathname));
  return seen;
}

test('approving a CLI sign-in in the browser issues its token', async ({ page, request }) => {
  await open(page, 'shop', 'alice');
  const start = await (await request.post(`${api}/auth/device`, { data: { client_name: 'test CLI' } })).json();
  await page.goto(start.verification_uri_complete);
  await expect(page.getByText(start.user_code)).toBeVisible();
  await page.getByRole('button', { name: 'Approve' }).click();
  await expect(page.getByRole('heading', { name: 'Approved' })).toBeVisible();
  const token = await request.post(`${api}/auth/device/token`, { data: { device_code: start.device_code } });
  expect(token.status()).toBe(200);
  expect((await token.json()).email).toBe(fixtures.users.alice.email);
});

test('a public host stays public and never sees a forged identity', async ({ page }) => {
  await page.setExtraHTTPHeaders({ 'App2it-Identity': 'forged.token.value' });
  await page.goto(app('demo'));
  expect(await result(page)).toEqual({ status: 'anonymous' });
});

test('signing in gives the app the right user and roles, and no app2it cookie', async ({ page }) => {
  await open(page, 'shop', 'alice', '/cart?x=1');
  const r = await result(page);
  expect(r.status).toBe('user');
  expect(r.user.email).toBe(fixtures.users.alice.email);
  expect(r.user.roles).toEqual(['admin']);
  expect(page.url()).toBe(app('shop', '/cart?x=1'));
  await expect(page.locator('#cookies')).not.toContainText('__Host-app2it');
});

test('a user without a grant is refused', async ({ page }) => {
  await open(page, 'shop', 'bob');
  await expect(page.getByText("You don't have access to shop.app2it.localhost")).toBeVisible();
  await expect(page.locator('#result')).toHaveCount(0);
});

test("one app's cookie doesn't open another", async ({ page, request }) => {
  await open(page, 'shop', 'alice');
  const value = await authCookie(page, 'shop');
  expect(value).toBeTruthy();
  const response = await request.get(app('kite'), { headers: { cookie: `__Host-app2it-auth=${value}`, 'sec-fetch-mode': 'navigate' }, maxRedirects: 0 });
  expect(response.status()).toBe(302);
  expect(response.headers().location).toMatch(/^\/_app2it\/start\?next=/);
});

test('a second app signs in silently with its own cookie', async ({ page }) => {
  await open(page, 'shop', 'alice');
  const seen = visits(page);
  await open(page, 'kite');
  expect((await result(page)).user.roles).toEqual(['user']);
  expect(seen).not.toContain('/auth/login');
  expect(await authCookie(page, 'kite')).not.toBe(await authCookie(page, 'shop'));
});

test('the token renews silently before it expires', async ({ page }) => {
  await open(page, 'shop', 'alice');
  const before = await authCookie(page, 'shop');
  await page.waitForTimeout(intoRenewal);
  const seen = visits(page);
  await open(page, 'shop');
  expect((await result(page)).status).toBe('user');
  expect(seen).toContain('/_app2it/start');
  expect(seen).not.toContain('/auth/login');
  expect(await authCookie(page, 'shop')).not.toBe(before);
});

test('a background request after expiry gets app2it_auth_required and the helper reloads', async ({ page }) => {
  await open(page, 'shop', 'alice');
  await page.waitForTimeout(pastExpiry);
  // The helper reloads as soon as it sees the 401, so the body is read on
  // the way through rather than from the finished response.
  let denied: { status: number; body: unknown } | undefined;
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    denied ??= { status: response.status(), body: await response.json() };
    await route.fulfill({ response });
  });
  const reloaded = page.waitForEvent('load');
  await page.locator('#me').click();
  await reloaded;
  expect(denied).toEqual({ status: 401, body: { error: 'app2it_auth_required' } });
  await expect(page.locator('#result')).toContainText('"status":"user"');
});

test('signing out of an app clears only that app', async ({ page }) => {
  await open(page, 'shop', 'alice');
  await open(page, 'kite');
  await open(page, 'shop');
  await page.locator('#logout').click();
  await expect(page.getByText('You are signed out of shop.app2it.localhost')).toBeVisible();
  expect(await authCookie(page, 'shop')).toBeUndefined();
  expect(await authCookie(page, 'kite')).toBeTruthy();
});

test('signing out of app2it ends app access at the next renewal', async ({ page }) => {
  await open(page, 'shop', 'alice');
  await page.goto(`${api}/console/`);
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('link', { name: 'Sign in with SSO' })).toBeVisible();
  await page.waitForTimeout(intoRenewal);
  const seen = visits(page);
  await page.goto(app('shop'));
  // The app2it session is gone, so renewal goes back through single sign-on.
  await expect.poll(() => seen.includes('/auth/login')).toBe(true);
});

test('a disabled user loses access at the next renewal', async ({ page, request }) => {
  await open(page, 'shop', 'carol');
  expect((await result(page)).status).toBe('user');
  expect((await request.post(`${api}/_test/disable?user=carol`)).status()).toBe(204);
  await page.waitForTimeout(intoRenewal);
  const seen = visits(page);
  const response = await page.goto(app('shop'));
  // Renewal goes through /_app2it/start to authorize, which refuses the
  // disabled account while its app2it session is still live.
  expect(seen).toContain('/_app2it/start');
  expect(seen).toContain('/auth/app/authorize');
  expect(seen).not.toContain('/_app2it/callback');
  expect(response?.status()).toBe(403);
  expect(new URL(page.url()).pathname).toBe('/auth/app/authorize');
  await expect(page.getByRole('heading', { name: 'No access' })).toBeVisible();
  await expect(page.getByText('Your app2it account is disabled. Ask your platform admin.')).toBeVisible();
  await expect(page.locator('#result')).toHaveCount(0);
});

test('sign-in never redirects off the app', async ({ page }) => {
  await open(page, 'shop', 'alice');
  for (const next of ['%2F%2Fevil.example%2F', '%2F%5Cevil.example', 'https%3A%2F%2Fevil.example', '%09%2F%2Fevil.example']) {
    await page.goto(app('shop', `/_app2it/start?next=${next}`));
    await expect(page.locator('#result'), next).toBeVisible();
    expect(new URL(page.url()).host, next).toBe('shop.app2it.localhost:4191');
    expect(new URL(page.url()).pathname, next).toBe('/');
    expect((await result(page)).status, next).toBe('user');
  }
});

test('a one-time code cannot be replayed', async ({ page, request }) => {
  // The callback is a redirect hop, which page.route doesn't see; the request
  // event does, and its headers include the cookies the browser sent.
  const callbacks: Request[] = [];
  page.on('request', (r) => { if (new URL(r.url()).pathname === '/_app2it/callback') callbacks.push(r); });
  await open(page, 'shop', 'alice');
  expect((await result(page)).status).toBe('user'); // the first use succeeded
  expect(callbacks).toHaveLength(1);
  const cookie = (await callbacks[0].allHeaders()).cookie ?? '';
  const state = cookie.split(/;\s*/).find((c) => c.startsWith('__Host-app2it-state='));
  expect(state).toMatch(/^__Host-app2it-state=.+/);
  // The same code with the same state cookie the browser sent with it.
  const replay = await request.get(callbacks[0].url(), { headers: { cookie: state! }, maxRedirects: 0 });
  expect(replay.status()).toBeGreaterThanOrEqual(400);
  expect(replay.status()).toBeLessThan(500);
  expect(setCookies(replay.headersArray()).filter((c) => /^__Host-app2it-auth=[^;]/.test(c))).toEqual([]);
});

test('the control plane refuses sign-in that bypasses the edge', async ({ request }) => {
  const host = 'shop.app2it.localhost';
  const start = (assertion?: string) => request.get(`${controlPlane}/_app2it/start?next=/`, {
    headers: { 'x-forwarded-host': host, ...(assertion ? { 'x-app2it-edge': assertion } : {}) }, maxRedirects: 0 });
  const now = Math.floor(Date.now() / 1000);
  expect((await start()).status()).toBe(403);
  expect((await start(`${now}.forged`)).status()).toBe(403);
  expect((await start(await edgeAssertion(request, host, now - 120))).status()).toBe(403); // stale
  expect((await start(await edgeAssertion(request, 'kite.app2it.localhost', now))).status()).toBe(403); // another host's
  // A fresh assertion for the host is what the edge sends, and is accepted.
  expect((await start(await edgeAssertion(request, host, now))).status()).toBe(302);
});

test('the app refuses an identity that did not come from app2it', async ({ request }) => {
  const response = await request.get(`${fixtureApp}/`, {
    headers: { 'app2it-identity': await forgedIdentity(request), 'x-forwarded-host': 'shop.app2it.localhost' } });
  expect(response.status()).toBe(200);
  expect(await response.text()).toContain(`${JSON.stringify({ status: 'invalid' }).replace(/"/g, '&quot;')}`);
});

test('the edge replaces a forged identity on a protected host', async ({ page, request }) => {
  await open(page, 'shop', 'alice');
  await page.setExtraHTTPHeaders({ 'App2it-Identity': await forgedIdentity(request) });
  await page.goto(app('shop'));
  const r = await result(page);
  expect(r.status).toBe('user');
  expect(r.user.email).toBe(fixtures.users.alice.email);
});

// consoleSignIn signs into the app2it console as user through Keycloak.
async function consoleSignIn(page: Page, user: string, path: string) {
  await page.goto(`${api}${path}`);
  await page.getByRole('link', { name: 'Sign in with SSO' }).click();
  await page.getByRole('textbox', { name: /username/i }).fill(fixtures.users[user].username);
  await page.getByRole('textbox', { name: /^password$/i }).fill(fixtures.password);
  await page.getByRole('button', { name: /sign in/i }).click();
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await page.goto(`${api}${path}`); // SSO may return to the console home
}

test('an owner protects an app in the console and makes it public again', async ({ page, browser }) => {
  await consoleSignIn(page, 'alice', '/console/projects/gate/access');
  const card = page.getByRole('region', { name: 'App sign-in' });
  await expect(card.getByText('Public', { exact: true })).toBeVisible();
  await card.getByRole('button', { name: 'Protect' }).click();
  await expect(card.getByText('Protected', { exact: true })).toBeVisible();

  const visitor = await browser.newPage();
  await visitor.goto(app('gate'));
  await expect(visitor.getByRole('textbox', { name: /username/i })).toBeVisible(); // sent to sign-in

  await card.getByRole('button', { name: 'Make public' }).click();
  await page.getByRole('dialog', { name: 'Make gate public?' }).getByRole('button', { name: 'Yes, make public' }).click();
  await expect(card.getByText('Public', { exact: true })).toBeVisible();
  await visitor.context().clearCookies();
  await visitor.goto(app('gate'));
  expect((await result(visitor)).status).toBe('anonymous');
  await visitor.close();
});

test('an unshared app is private until its owner asks and an admin approves', async ({ browser }) => {
  const as = async () => (await browser.newContext()).newPage();
  const [owner, admin, visitor] = [await as(), await as(), await as()];
  const reason = 'Anyone should see the menu';

  await open(owner, 'mine', 'alice');
  expect((await result(owner)).user.email).toBe(fixtures.users.alice.email);
  await open(admin, 'mine', 'dana'); // a platform admin has no way in either
  await expect(admin.getByRole('heading', { name: /no access/i })).toBeVisible();

  await consoleOpen(owner, '/console/projects/mine/access');
  const asked = owner.getByRole('region', { name: 'App sign-in' });
  await asked.getByRole('button', { name: 'Make public' }).click();
  const dialog = owner.getByRole('dialog', { name: 'Make mine public?' });
  await expect(dialog.getByRole('button', { name: 'Yes, make public' })).toBeDisabled(); // needs a reason
  await dialog.getByRole('textbox').fill(reason);
  await dialog.getByRole('button', { name: 'Yes, make public' }).click();
  await expect(asked.getByText('Waiting for a platform admin')).toBeVisible();
  await expect(asked.getByText('Protected', { exact: true })).toBeVisible();
  await visitor.goto(app('mine'));
  await expect(visitor.getByRole('textbox', { name: /username/i })).toBeVisible(); // still private

  await consoleOpen(admin, '/console/admin/apps');
  await expect(admin.getByRole('row', { name: /mine/ }).getByText(`asks to be public: ${reason}`)).toBeVisible();
  await admin.goto(`${api}/console/projects/mine/access`);
  const card = admin.getByRole('region', { name: 'App sign-in' });
  await expect(card.getByText(reason)).toBeVisible();
  await card.getByRole('button', { name: 'Make public' }).click();
  await admin.getByRole('dialog', { name: 'Make mine public?' }).getByRole('button', { name: 'Yes, make public' }).click();
  await expect(card.getByText('Public', { exact: true })).toBeVisible();

  await visitor.context().clearCookies();
  await visitor.goto(app('mine'));
  expect((await result(visitor)).status).toBe('anonymous');
  for (const page of [owner, admin, visitor]) await page.context().close();
});

// consoleOpen opens a console page for someone who has already signed in to an
// app, so the provider doesn't ask for a password again.
async function consoleOpen(page: Page, path: string) {
  await page.goto(`${api}${path}`);
  const signIn = page.getByRole('link', { name: 'Sign in with SSO' });
  const signedIn = page.getByRole('button', { name: 'Sign out' });
  await expect(signIn.or(signedIn)).toBeVisible();
  if (await signIn.isVisible()) {
    await signIn.click();
    await expect(signedIn).toBeVisible();
    await page.goto(`${api}${path}`);
  }
}
