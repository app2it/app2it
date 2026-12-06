import { expect, test, type Browser, type BrowserContext, type Page } from '@playwright/test';
import { api, app, appCookie, app2it, clearAppCookie, domain, oktaSignIn, user, type Who } from './live';

const esc = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// signedIn opens label in a fresh context as who, through Okta, and waits
// for the app. A refused user never reaches the app page, so refusals pass
// a looser target (the app host or the app2it host) and assert the heading.
async function signedIn(browser: Browser, who: Who, label = 'auth-demo', target?: RegExp) {
  const context = await browser.newContext();
  try {
    const page = await context.newPage();
    await page.goto(app(label));
    await oktaSignIn(page, who, target ?? new RegExp(`^${esc(app(label))}`));
    return { context, page };
  } catch (e) {
    // After a test timeout the context is already gone; keep the real error.
    await context.close().catch(() => {});
    throw e;
  }
}
// A refused user lands on the API host or the app host, nowhere else.
const refusedTarget = (label = 'auth-demo') => new RegExp(`^https://(api|${esc(label)})\\.${esc(domain())}`);
// grantCarol re-grants without masking an earlier failure; an existing grant is fine.
function grantCarol() {
  try {
    app2it('protect', 'grant', '--user', user('carol').email, '--role', 'user', '--project', 'auth-demo');
  } catch (e) {
    if (!/already|exists/i.test(String(e))) console.error('re-grant of carol failed:', e);
  }
}
// trackLogin records whether the browser was sent through app2it's /auth/login.
function trackLogin(page: Page) {
  const seen: string[] = [];
  page.on('request', (r) => { if (r.url().startsWith(`${api()}/auth/login`)) seen.push(r.url()); });
  return seen;
}
async function me(page: Page, label = 'auth-demo') {
  return page.request.get(app(label, '/api/me'), { failOnStatusCode: false });
}

test('public and protected apps coexist', async ({ page }) => {
  const login = trackLogin(page);
  await page.goto(app('lantern'));
  await expect(page).toHaveURL(new RegExp(`^${esc(app('lantern'))}`));
  expect(login).toHaveLength(0);
  await page.goto(app('auth-demo'));
  expect(login.length).toBeGreaterThan(0); // protected: sent to app2it sign-in
});


test('alice signs in with her email and admin role; a forged identity is replaced', async ({ browser }) => {
  let context: BrowserContext | undefined;
  try {
    const s = await signedIn(browser, 'alice');
    context = s.context;
    const page = s.page;
    const r = await me(page);
    expect(r.status()).toBe(200);
    const body = await r.json();
    expect(body.email).toBe(user('alice').email);
    expect(body.roles).toContain('admin');
    const names = (await context.cookies(app('auth-demo'))).map((c) => c.name).filter((n) => /app2it/i.test(n));
    expect(names).toEqual(['__Host-app2it-auth']);
    const forged = await page.request.get(app('auth-demo', '/api/me'), { headers: { 'app2it-identity': 'forged.claims.bob' } });
    expect((await forged.json()).email).toBe(user('alice').email);
  } finally {
    await context?.close();
  }
});

test('bob is refused', async ({ browser }) => {
  let context: BrowserContext | undefined;
  try {
    const s = await signedIn(browser, 'bob', 'auth-demo', refusedTarget());
    context = s.context;
    const page = s.page;
    await expect(page.getByRole('heading', { name: /no access/i })).toBeVisible();
    expect((await me(page)).status()).toBe(401);
  } finally {
    await context?.close();
  }
});

test('signing out of one app keeps the other; signing out of app2it needs Okta again', async ({ browser }) => {
  let context: BrowserContext | undefined;
  try {
    const s = await signedIn(browser, 'alice');
    context = s.context;
    const page = s.page;
    await page.goto(app('auth-demo-2'));
    await expect(page.locator('#result')).toContainText(user('alice').email); // silent, own cookie
    await page.goto(app('auth-demo'));
    await page.getByRole('button', { name: 'Sign out of this app' }).click();
    await expect(page.getByRole('heading', { name: /signed out/i })).toBeVisible();
    expect((await me(page, 'auth-demo-2')).status()).toBe(200);
    // app2it sign-out: the console's Sign out ends the app2it session.
    await page.goto(`${api()}/console/`);
    const out = page.waitForResponse((r) => r.url().endsWith('/auth/logout') && r.ok());
    await page.getByRole('button', { name: 'Sign out' }).click();
    await out;
    await clearAppCookie(context, 'auth-demo');
    const login = trackLogin(page);
    await page.goto(app('auth-demo'));
    // Without an app2it session the app sends her to /auth/login. Okta may keep
    // its own session and return her at once; that is fine.
    await expect.poll(() => login.length).toBeGreaterThan(0);
  } finally {
    await context?.close();
  }
});


test('removing a grant refuses at the next renewal', async ({ browser }) => {
  let context: BrowserContext | undefined;
  try {
    const s = await signedIn(browser, 'carol');
    context = s.context;
    const page = s.page;
    expect((await me(page)).status()).toBe(200);
    app2it('protect', 'revoke', '--user', user('carol').email, '--role', 'user', '--project', 'auth-demo');
    try {
      // The edge never renews a fresh token, so renewal is forced by deleting
      // the cookie (the app2it session stays). The near-expiry renewal branch
      // is covered by the local harness, not here.
      // Soft: documents the current window (the token outlives the grant), not a requirement.
      expect.soft((await me(page)).status()).toBe(200);
      await clearAppCookie(context, 'auth-demo');
      await page.goto(app('auth-demo'));
      await expect(page.getByRole('heading', { name: /no access/i })).toBeVisible();
    } finally {
      grantCarol();
    }
  } finally {
    await context?.close();
  }
});


test("CloudFront never serves one user's cached response to another", async ({ browser }) => {
  // CloudFront max_ttl is 1s, so a hit only shows inside that window: prime,
  // then race two reads, and retry a few times until a hit is observed.
  const ctxs: BrowserContext[] = [];
  try {
    const alice = await signedIn(browser, 'alice');
    ctxs.push(alice.context);
    const carol = await signedIn(browser, 'carol');
    ctxs.push(carol.context);
    expect((await me(carol.page)).status(), 'carol needs her grant — was it restored after the revocation test?').toBe(200);
    const get = (p: Page) => p.request.get(app('auth-demo', '/cached'), { failOnStatusCode: false });
    let hit = false;
    for (let i = 0; i < 5 && !hit; i++) {
      const prime = await get(alice.page);
      const primeBody = await prime.json();
      expect(primeBody.email).toBe(user('alice').email);
      const [a, c] = await Promise.all([get(alice.page), get(carol.page)]);
      const cBody = await c.json();
      expect(cBody.email).toBe(user('carol').email); // never alice's copy
      const aBody = await a.json();
      expect(aBody.email).toBe(user('alice').email);
      if (/hit/i.test(a.headers()['x-cache'] ?? '') || aBody.at === primeBody.at) hit = true;
    }
    expect(hit, 'no CloudFront cache hit observed; the check proved nothing').toBe(true);
    const anon = await browser.newContext();
    ctxs.push(anon);
    const asAnon = await anon.request.get(app('auth-demo', '/cached'), { maxRedirects: 0, failOnStatusCode: false });
    expect([401, 302]).toContain(asAnon.status());
    expect(await asAnon.text()).not.toContain(user('alice').email);
  } finally {
    await Promise.all(ctxs.map((c) => c.close()));
  }
});


test("one app's cookie doesn't open another", async ({ browser }) => {
  const ctxs: BrowserContext[] = [];
  try {
    const { context } = await signedIn(browser, 'alice');
    ctxs.push(context);
    const stranger = await browser.newContext();
    ctxs.push(stranger);
    const cookie = await appCookie(context, 'auth-demo');
    expect(cookie).toBeTruthy();
    const headers = { cookie: `__Host-app2it-auth=${cookie!.value}` };
    // Positive control: the hand-built header works on the app it was issued for.
    const own = await stranger.request.get(app('auth-demo', '/api/me'), { headers, failOnStatusCode: false });
    expect(own.status()).toBe(200);
    const other = await stranger.request.get(app('auth-demo-2', '/api/me'), { headers, failOnStatusCode: false });
    expect(other.status()).toBe(401);
  } finally {
    await Promise.all(ctxs.map((c) => c.close()));
  }
});

