import { expect, type APIRequestContext, type Page } from '@playwright/test';

export interface Fixtures {
  password: string;
  cli_token: string;
  users: Record<string, { username: string; email: string }>;
  projects: Record<string, { name: string; slug: string }>;
  orgs: Record<string, { name: string }>;
}

export async function loadFixtures(request: APIRequestContext): Promise<Fixtures> {
  const response = await request.get('/_test/fixtures');
  expect(response.ok()).toBeTruthy();
  return response.json() as Promise<Fixtures>;
}

export async function signIn(page: Page, fixtures: Fixtures, user: string): Promise<void> {
  const account = fixtures.users[user];
  if (!account) throw new Error(`unknown fixture user ${user}`);
  await page.goto('/console/');
  const signInLink = page.getByRole('link', { name: 'Sign in with SSO' });
  const signOut = page.getByRole('button', { name: 'Sign out' });
  // At phone widths and 200% zoom, Sign out lives in the navigation drawer.
  const openNavigation = page.getByRole('button', { name: 'Open navigation' });
  await expect(signInLink.or(signOut).or(openNavigation)).toBeVisible();
  if (await openNavigation.isVisible()) await openNavigation.click();
  if (await signOut.isVisible()) {
    await signOut.click();
    await expect(signInLink).toBeVisible();
  }
  // App2it sign-out leaves the Keycloak session. The next SSO redirect would
  // skip the form and return the previous identity.
  await page.context().clearCookies();
  await signInLink.click();
  await page.getByRole('textbox', { name: /username/i }).fill(account.username);
  // Keycloak's login theme exposes this control as a textbox named Password.
  // The visible word is not a label Playwright can target with getByLabel.
  await page.getByRole('textbox', { name: /^password$/i }).fill(fixtures.password);
  await page.getByRole('button', { name: /sign in/i }).click();
  await expect(page.getByRole('heading', { name: 'Projects', exact: true, level: 1 })).toBeVisible();
}

export function failOnPageError(page: Page): void {
  page.on('pageerror', (error) => {
    throw error;
  });
}
