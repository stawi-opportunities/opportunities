import { expect, test, type Page } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';
import { candidateState, routeSession, signIn } from '../support/session';
import { postingBackend } from '../support/posts';

// A release replaces the hashed files in /app/assets/: a page opened before
// it gets 404 for them. It reloads once, then says so (assets/js/page-files.js).
test.use({ viewport: { width: 390, height: 844 } });
test.beforeEach(({}, info) => {
  test.skip(info.project.name !== 'mobile', 'one project is enough');
});

/** Answers 404 for a script file while `gone` holds. */
async function missing(page: Page, file: RegExp, gone: () => boolean = () => true) {
  const seen = { misses: 0 };
  await page.route(file, async (route) => {
    if (!gone()) return route.fallback();
    seen.misses += 1;
    return route.fulfill({ status: 404, contentType: 'text/html', body: 'Page not found' });
  });
  return seen;
}

function pageLoads(page: Page, path: string) {
  const n = { count: 0 };
  page.on('request', (r) => {
    if (r.isNavigationRequest() && new URL(r.url()).pathname === path) n.count += 1;
  });
  return n;
}

const message = (page: Page) => page.getByRole('alert').filter({ hasText: 'did not load' });

for (const [what, file] of [
  ['main script', /\/app\/assets\/main-[^/]+\.js$/],
  ['page part', /\/app\/assets\/ListingBrowser-[^/]+\.js$/],
] as const) {
  test(`a missing ${what}: one reload and the page works`, async ({ page }) => {
    await mockBackends(page);
    const loads = pageLoads(page, '/jobs/');
    await missing(page, file, () => loads.count < 2);
    await page.goto('/jobs/');
    await islandReady(page, 'mount-listing');
    expect(loads.count).toBe(2);
    await expect(message(page)).toHaveCount(0);
  });

  test(`a ${what} still missing after the reload: a message, no loop`, async ({ page }) => {
    await mockBackends(page);
    await missing(page, file);
    const loads = pageLoads(page, '/jobs/');
    await page.goto('/jobs/');
    await expect(message(page)).toBeVisible();
    await page.waitForTimeout(1500);
    expect(loads.count).toBe(2);

    // The button works once the files are there.
    await page.unrouteAll({ behavior: 'ignoreErrors' });
    await mockBackends(page);
    await page.getByRole('button', { name: 'Reload page' }).click();
    await islandReady(page, 'mount-listing');
    await expect(message(page)).toHaveCount(0);
  });
}

test('the sign-in return page signs in after its reload', async ({ page }) => {
  let first = true;
  const seen = await missing(page, /\/app\/assets\/AuthCallback-[^/]+\.js$/, () => first && !(first = false));
  const returns = pageLoads(page, '/auth/callback/');
  await mockBackends(page);
  await routeSession(page, candidateState());
  await page.goto('/login/?next=%2Fdashboard%2F');
  await page.waitForURL((u) => u.pathname === '/dashboard/', { timeout: 20_000 });
  await islandReady(page, 'mount-dashboard');
  expect(seen.misses).toBe(1);
  expect(returns.count).toBe(2);
  await expect(page.getByTestId('plan-badge')).toBeVisible();
});

test('the sign-in return page does not reload for another part of the page', async ({ page }) => {
  const onReturn = () => new URL(page.url()).pathname === '/auth/callback/';
  const seen = await missing(page, /\/app\/assets\/AccountIsland-[^/]+\.js$/, onReturn);
  const returns = pageLoads(page, '/auth/callback/');
  await mockBackends(page);
  await routeSession(page, candidateState());
  await page.goto('/login/?next=%2Fdashboard%2F');
  // /login/ shows the return path before it leaves for the sign-in.
  await page.waitForURL((u) => u.pathname === '/auth/callback/', { timeout: 20_000 });
  await islandReady(page, 'mount-dashboard');
  expect(seen.misses).toBe(1);
  expect(returns.count).toBe(1);
});

test('a half-filled job post is kept: a message, no reload', async ({ page }) => {
  await signIn(page, candidateState(), '/post-job/', '/post-job/', postingBackend({}).install);
  const town = page.getByLabel('Town or area');
  await town.fill('Kisumu');
  const loads = pageLoads(page, '/post-job/');
  await page.evaluate(() =>
    window.dispatchEvent(Object.assign(new Event('vite:preloadError'), { payload: new TypeError('gone') }))
  );
  await expect(message(page)).toContainText('not saved');
  await page.getByRole('button', { name: 'Not now' }).click();
  await expect(message(page)).toHaveCount(0);
  await expect(town).toHaveValue('Kisumu');
  expect(loads.count).toBe(0);
});
