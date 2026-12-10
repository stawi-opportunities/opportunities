import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { API, mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { mockAdminApi } from '../support/admin';

// Admin (internal): sign-in through the real auth runtime against a stub IdP
// with the admin role, then the shell on phone and desktop.

async function signInAdmin(page: Page, roles = ['admin'], refuse = false) {
  await mockBackends(page);
  await mockIdp(page, { roles });
  await mockAdminApi(page);
  if (refuse) {
    // The api's gate: an admin role, but not of the operator tenancy (or no
    // crawl-operator permission). Registered last, so it wins.
    await page.route(`${API}/opportunities/admin/**`, (r) =>
      r.fulfill({
        status: 403,
        headers: { 'access-control-allow-origin': '*' },
        json: { error: { code: 'forbidden', message: 'owner or admin of the operator tenancy required' } },
      }),
    );
  }
  await page.goto('/admin/');
  await page.getByRole('button', { name: 'Sign in' }).click();
  // The site-wide /auth/callback/ (candidate app) completes the code
  // exchange and stores the session; its own onward routing is not under
  // test here, so return to admin once the token request has been made.
  await page.waitForResponse((r) => r.url().endsWith('/oauth2/token'));
  await page.waitForFunction(() => !/[?&]code=/.test(location.search) || document.querySelector('h1'));
  await page.goto('/admin/');
}

test('signed out: a sign-in screen, not "access denied"', async ({ page }) => {
  await mockBackends(page);
  await page.goto('/admin/sources');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(/^Sign in to /);
  await expect(page.getByRole('link', { name: /^Back to / })).toHaveAttribute('href', '/');
});

test('signed in without the admin role: told plainly, with a way back', async ({ page }) => {
  await signInAdmin(page, []);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText("You don't have access to this admin area");
  await expect(page.getByText('not an admin or moderator of the Stawi CV partition')).toBeVisible();
  await expect(page.getByRole('link', { name: /^Back to / })).toHaveAttribute('href', '/');
});

test('a moderator gets Posts to review and nothing else', async ({ page }) => {
  await signInAdmin(page, ['moderator']);
  await expect(page).toHaveURL(/\/admin\/jobs\?review=posts$/);
  // The sidebar (a closed drawer on phones) lists one section.
  await expect(page.locator('#sidebar nav[aria-label="Admin sections"] a')).toHaveText(['Posts to review']);
  await page.goto('/admin/sources');
  await expect(page).toHaveURL(/\/admin\/jobs\?review=posts$/);
});

test('admin role but the api refuses (403): the no-access page, not broken panels', async ({ page }) => {
  await signInAdmin(page, ['admin'], true);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText("You don't have access to this admin area");
  await expect(page.getByText('not an operator of the Stawi CV admin')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  await expect(page.getByRole('link', { name: /^Back to / })).toHaveAttribute('href', '/');
  // The console's shell (sidebar, pages) is gone.
  await expect(page.locator('#sidebar')).toHaveCount(0);
});

test('phone: the sidebar is a drawer that opens, traps focus and closes', async ({ page, viewport }) => {
  test.skip((viewport?.width ?? 0) >= 768, 'phone only');
  await signInAdmin(page);
  const drawer = page.locator('#sidebar');
  await expect(drawer).toBeHidden();
  // Content is not covered by the sidebar.
  const mainLeft = await page.locator('#main-content').evaluate((el) => el.getBoundingClientRect().left);
  expect(mainLeft).toBeLessThan(40);

  await page.getByRole('button', { name: 'Menu' }).click();
  await expect(drawer).toBeVisible();
  await expect(page.getByRole('button', { name: 'Close menu' })).toHaveAttribute('aria-expanded', 'true');
  await drawer.getByRole('link', { name: 'Sources' }).click();
  await expect(page).toHaveURL(/\/admin\/sources$/);
  await expect(drawer).toBeHidden();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('phone: Tab cycles through the drawer and its close button; Escape closes', async ({ page, viewport }) => {
  test.skip((viewport?.width ?? 0) >= 768, 'phone only');
  await signInAdmin(page);
  const drawer = page.locator('#sidebar');
  await page.getByRole('button', { name: 'Menu' }).click();
  await expect(drawer).toBeVisible();
  const close = page.getByRole('button', { name: 'Close menu' });
  // Focus starts in the drawer; Shift+Tab from its first control reaches the toggle.
  await expect(drawer.locator(':focus')).toHaveCount(1);
  await page.keyboard.press('Shift+Tab');
  await expect(close).toBeFocused();
  // Shift+Tab again wraps to the drawer's last control, never the page behind.
  await page.keyboard.press('Shift+Tab');
  await expect(drawer.locator(':focus')).toHaveCount(1);
  // Forward all the way round comes back to the toggle, and Enter closes.
  for (let i = 0; i < 40; i++) {
    if (await close.evaluate((el) => el === document.activeElement)) break;
    await page.keyboard.press('Tab');
    const inCycle = await page.evaluate(
      () => !!document.activeElement?.closest('#sidebar') || document.activeElement?.getAttribute('aria-controls') === 'sidebar'
    );
    expect(inCycle).toBe(true);
  }
  await expect(close).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(drawer).toBeHidden();

  await page.getByRole('button', { name: 'Menu' }).click();
  await expect(drawer).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(drawer).toBeHidden();
  await expect(page.getByRole('button', { name: 'Menu' })).toBeFocused();
});

test('desktop: sidebar always shown, current section marked', async ({ page, viewport }) => {
  test.skip((viewport?.width ?? 0) < 768, 'desktop only');
  await signInAdmin(page);
  const nav = page.getByRole('navigation', { name: 'Admin sections' });
  await expect(nav).toBeVisible();
  await expect(nav.getByRole('link', { name: 'Ops' })).toHaveAttribute('aria-current', 'page');
  await expect(page.getByRole('button', { name: 'Menu' })).toBeHidden();
});

test('skip link jumps to the main content', async ({ page }) => {
  await signInAdmin(page);
  await expect(page.getByRole('navigation', { name: 'Breadcrumb' })).toBeVisible();
  await page.keyboard.press('Tab');
  const skip = page.getByRole('link', { name: 'Skip to main content' });
  await expect(skip).toBeFocused();
  await expect(skip).toHaveAttribute('href', '#main-content');
});

test('admin home: no serious or critical axe violations', async ({ page }) => {
  await signInAdmin(page);
  await expect(page.getByText('Recently seen jobs')).toBeVisible();
  await page.waitForLoadState('networkidle');
  const r = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']).analyze();
  const blocking = r.violations
    .filter((v) => v.impact === 'serious' || v.impact === 'critical')
    .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')}`));
  expect(blocking).toEqual([]);
});

test('Jobs: "Posts to review" lists held free posts; Approve releases one, Reject hides with a reason', async ({ page }) => {
  await signInAdmin(page);
  await page.goto('/admin/jobs');
  await expect(page.getByRole('cell', { name: /Data Analyst/ })).toBeVisible();
  await page.getByRole('button', { name: 'Posts to review' }).click();
  await expect(page).toHaveURL(/review=posts/);
  const row = page.getByRole('row', { name: /House help/ });
  await expect(row).toContainText('Post');
  await expect(row).toContainText('in review');
  await expect(page.getByRole('cell', { name: /Data Analyst/ })).toHaveCount(0);

  await row.click();
  await expect(page.getByRole('button', { name: 'Approve' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Reject' })).toBeVisible();
  await page.getByRole('button', { name: 'Approve' }).click();
  await expect(page.getByText('Post approved: it is live')).toBeVisible();
  await expect(page.getByText('No posts waiting for review.')).toBeVisible();
});

test('Jobs: Reject asks for a reason and hides the post with it', async ({ page }) => {
  await signInAdmin(page);
  const mock = await mockAdminApi(page);
  await page.goto('/admin/jobs?review=posts');
  await page.getByRole('row', { name: /House help/ }).click();
  page.once('dialog', (d) => void d.accept('asks for a registration fee'));
  await page.getByRole('button', { name: 'Reject' }).click();
  await expect(page.getByText('Post rejected')).toBeVisible();
  const del = mock.calls.find((c) => c.method === 'DELETE')!;
  expect(del.path).toBe('/admin/opportunities/house-help-kisumu-66666666');
  expect(del.query.get('reason')).toBe('rejected: asks for a registration fee');
});
