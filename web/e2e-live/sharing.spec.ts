import { expect, test, type Page } from '@playwright/test';
import { api, app, domain, oktaSignIn } from './live';

// A new app's whole path from private to public, with real sign-in. The app
// in MA5_SHARING_APP must be private, owned by alice and shared with nobody;
// carol must be a platform admin, and the sign-in check must be on block.
const label = process.env.MA5_SHARING_APP ?? '';
const host = (names: string) => new RegExp(`^https://(${names})\\.${domain().replaceAll('.', '\\.')}/`);

async function consoleOpen(page: Page, path: string) {
  await page.goto(api() + path);
  const signIn = page.getByRole('link', { name: 'Sign in with SSO' });
  const signedIn = page.getByRole('button', { name: 'Sign out' });
  await expect(signIn.or(signedIn)).toBeVisible();
  if (await signIn.isVisible()) {
    await signIn.click();
    await expect(signedIn).toBeVisible();
    await page.goto(api() + path);
  }
}

test('an unshared app is private until its owner asks and an admin approves', async ({ browser }) => {
  const as = async () => (await browser.newContext()).newPage();
  const [owner, admin, other, visitor] = [await as(), await as(), await as(), await as()];
  const reason = 'Anyone should see the menu';

  await owner.goto(app(label));
  await oktaSignIn(owner, 'alice', host(label));
  expect((await owner.goto(app(label)))?.status()).toBe(200);
  for (const [page, who] of [[other, 'bob'], [admin, 'carol']] as const) {
    await page.goto(app(label));
    await oktaSignIn(page, who, host(`api|${label}`));
    await expect(page.getByRole('heading', { name: /no access/i })).toBeVisible();
  }

  await consoleOpen(owner, `/console/projects/${label}/access`);
  const asked = owner.getByRole('region', { name: 'App sign-in' });
  await asked.getByRole('button', { name: 'Make public' }).click();
  const dialog = owner.getByRole('dialog');
  await expect(dialog.getByRole('button', { name: 'Yes, make public' })).toBeDisabled();
  await dialog.getByRole('textbox').fill(reason);
  await dialog.getByRole('button', { name: 'Yes, make public' }).click();
  await expect(asked.getByText('Waiting for a platform admin')).toBeVisible();
  await visitor.goto(app(label));
  await expect(visitor).not.toHaveURL(host(label)); // sent to sign-in

  await consoleOpen(admin, '/console/admin/apps');
  await expect(admin.getByText(`asks to be public: ${reason}`)).toBeVisible();
  await admin.goto(`${api()}/console/projects/${label}/access`);
  const card = admin.getByRole('region', { name: 'App sign-in' });
  await expect(card.getByText(reason)).toBeVisible();
  await card.getByRole('button', { name: 'Make public' }).click();
  await admin.getByRole('dialog').getByRole('button', { name: 'Yes, make public' }).click();
  await expect(card.getByText('Public', { exact: true })).toBeVisible();

  // The change takes up to about a minute to reach every CloudFront server.
  await expect(async () => {
    await visitor.context().clearCookies();
    const answer = await visitor.goto(app(label));
    expect(visitor.url()).toMatch(host(label));
    expect(answer?.status()).toBe(200);
  }).toPass({ timeout: 90_000, intervals: [5_000] });
});
