import { execFileSync } from 'node:child_process';
import { expect, type BrowserContext, type Page } from '@playwright/test';

function need(name: string): string {
  const v = process.env[name];
  if (!v) throw new Error(`${name} is not set; run through scripts/ma5-live.sh`);
  return v;
}
export const domain = () => need('MA5_DOMAIN');
export const api = () => `https://api.${domain()}`;
export const app = (label: string, path = '/') => `https://${label}.${domain()}${path}`;

export type Who = 'alice' | 'bob' | 'carol';
export const user = (who: Who) => ({
  username: need(`MA5_${who.toUpperCase()}_USERNAME`),
  password: need(`MA5_${who.toUpperCase()}_PASSWORD`),
  email: need(`MA5_${who.toUpperCase()}_EMAIL`),
});

// oktaSignIn completes Okta's hosted sign-in (Identity Engine two-step or
// classic one-page) and waits until the browser is back on target.
export async function oktaSignIn(page: Page, who: Who, target: RegExp) {
  const u = user(who);
  const name = page.getByRole('textbox', { name: /username|email/i });
  await expect(name).toBeVisible();
  await name.fill(u.username);
  // Okta Identity Engine asks for the username, then "Verify with your
  // password"; its field's accessible name is not exactly "Password".
  const password = page.locator('input[type="password"]');
  if (!(await password.isVisible())) await page.getByRole('button', { name: /next/i }).click();
  await password.fill(u.password);
  await page.getByRole('button', { name: /sign in|verify|log in/i }).click();
  await page.waitForURL(target);
}

export async function appCookie(context: BrowserContext, label: string) {
  return (await context.cookies(app(label))).find((c) => c.name === '__Host-app2it-auth');
}
export async function clearAppCookie(context: BrowserContext, label: string) {
  const keep = (await context.cookies()).filter((c) => !(c.name === '__Host-app2it-auth' && c.domain === `${label}.${domain()}`));
  await context.clearCookies();
  await context.addCookies(keep);
}

// The CLI binary ma5-live.sh built; grants change through the real API.
export function app2it(...args: string[]) {
  return execFileSync(need('MA5_APP2IT_BIN'), args, { encoding: 'utf8' });
}
