import { expect, test, type Page } from '@playwright/test';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { failOnPageError, loadFixtures, signIn, type Fixtures } from './support';

// WCAG 1.4.4 and 1.4.10: 200% browser zoom on a 1280px window is a 640px
// CSS viewport at device scale 2; 200% text resize keeps the window and
// doubles the root font size. Tables and log boxes scroll inside their cards.

const shots = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'output', 'playwright', 'zoom');
const ownerPaths = ['/console/', '/console/projects/lantern', '/console/projects/lantern/usage', '/console/account', '/console/cli', '/console/organizations', '/console/organizations/harbor'];
const adminPaths = ['/console/admin/projects', '/console/admin/users', '/console/admin/audit', '/console/admin/activity', '/console/admin/status', '/console/admin/usage', '/console/organizations/harbor/usage'];

let fixtures: Fixtures;

test.beforeAll(async ({ request }) => {
  fixtures = await loadFixtures(request);
});

test.beforeEach(async ({ page }) => {
  failOnPageError(page);
});

async function check(page: Page, route: string, label: string, textZoom: boolean, font = '') {
  await page.goto(route);
  if (textZoom) await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
  if (font) await page.addStyleTag({ content: `* { font-family: ${font} !important; }` });
  await expect(page.locator('main h1').first()).toBeVisible();
  const problems = await page.evaluate(() => {
    const found: string[] = [];
    const root = document.documentElement;
    if (root.scrollWidth - root.clientWidth > 1) found.push(`page overflows by ${root.scrollWidth - root.clientWidth}px`);
    for (const element of Array.from(document.querySelectorAll<HTMLElement>('main *, header *, .sidebar *'))) {
      if (element.closest('.table-wrap, .codebox, .sr-only, dialog:not([open])')) continue;
      const style = getComputedStyle(element);
      const clips = ['hidden', 'clip'].includes(style.overflowX) || ['hidden', 'clip'].includes(style.overflowY);
      if (clips && (element.scrollWidth - element.clientWidth > 1 || element.scrollHeight - element.clientHeight > 1)) {
        found.push(`${element.tagName.toLowerCase()}.${element.className} clips its content`);
      }
      // Visible overflow: a link or button whose label spills past its box.
      if (element.matches('a, button') && element.offsetParent && element.scrollWidth - element.clientWidth > 1) {
        found.push(`${element.tagName.toLowerCase()} "${element.textContent?.trim()}" overflows its box`);
      }
    }
    return found;
  });
  await page.screenshot({ path: path.join(shots, `${label}${route.replace(/\//g, '_')}.png`), fullPage: true });
  expect(problems, `${route} (${label})`).toEqual([]);
}

test.describe('200% browser zoom', () => {
  test.use({ viewport: { width: 640, height: 400 }, deviceScaleFactor: 2 });

  test('owner and admin pages reflow without loss at 200% zoom', async ({ page }) => {
    test.setTimeout(120_000);
    await signIn(page, fixtures, 'owner');
    for (const route of ownerPaths) await check(page, route, 'zoom-owner', false);
    await page.goto('/console/');
    await page.getByRole('button', { name: 'Open navigation' }).click();
    // The drawer scrolls at this height; every entry, including Sign out, is reachable.
    const signOut = page.getByRole('dialog', { name: 'Navigation' }).getByRole('button', { name: 'Sign out' });
    await signOut.scrollIntoViewIfNeeded();
    await expect(signOut).toBeInViewport();
    await page.keyboard.press('Escape');
    await signIn(page, fixtures, 'admin');
    for (const route of adminPaths) await check(page, route, 'zoom-admin', false);
  });
});

test.describe('200% text size', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('owner and admin pages keep text readable when text is resized to 200%', async ({ page }) => {
    test.setTimeout(120_000);
    await signIn(page, fixtures, 'owner');
    for (const route of ownerPaths) await check(page, route, 'text-owner', true);
    await signIn(page, fixtures, 'admin');
    for (const route of adminPaths) await check(page, route, 'text-admin', true);
  });

  // The system font differs by computer, and Linux's is wider than a Mac's.
  test.describe('in a wide font', () => {
    test.use({ bypassCSP: true }); // to add the font's style

    test('pages still fit', async ({ page }) => {
      test.setTimeout(120_000);
      await signIn(page, fixtures, 'admin');
      for (const route of [...ownerPaths, ...adminPaths]) await check(page, route, 'text-wide', true, 'Verdana, "DejaVu Sans"');
    });
  });
});
