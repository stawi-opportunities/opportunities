import type { Page } from '@playwright/test';
import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, LAST_DAY_SLUG, NOW, SCHOLARSHIP_SLUG } from '../fixtures/data.mjs';

// The island must take over the server's markup without repainting it
// (ui/app/src/ssr/mount.tsx). createRoot over server HTML replaces every
// node with an identical new one after the bundle runs; the browser reports
// the new heading or row as a new, later LCP. These tests hold the bundle
// back, tag the server's nodes, let the island mount, and check the tagged
// nodes are still the ones on screen, with no hydration mismatch logged.

const MISMATCH = /island hydration mismatch|Hydration failed|didn't match|Minified React error #4(18|19|21|23|25)/i;

/** Holds the app bundle until release(), so the server's nodes can be tagged first. */
async function holdBundle(page: Page): Promise<() => void> {
  let release!: () => void;
  const gate = new Promise<void>((r) => (release = r));
  await page.route(/\/app\/assets\/main-[^/]+\.js$/, async (route) => {
    await gate;
    await route.continue();
  });
  return release;
}

function collectErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text());
  });
  page.on('pageerror', (e) => errors.push(String(e)));
  return errors;
}

async function tag(page: Page, selector: string): Promise<void> {
  // The bundle is held, so DOMContentLoaded waits on it: wait for the parsed node.
  await page.locator(selector).first().waitFor({ state: 'attached' });
  await page.locator(selector).first().evaluate((el) => {
    (el as unknown as { __server: boolean }).__server = true;
  });
}

async function stillTagged(page: Page, selector: string): Promise<boolean> {
  return page
    .locator(selector)
    .first()
    .evaluate((el) => (el as unknown as { __server?: boolean }).__server === true);
}

for (const [path, mount] of [
  ['/?country=IN', 'mount-home-live-jobs'],
  ['/jobs/', 'mount-listing'],
  ['/l/ke/', 'mount-listing'],
  ['/categories/healthcare/', 'mount-listing'],
] as const) {
  test(`${path}: the island hydrates the server rows in place`, async ({ page }) => {
    const errors = collectErrors(page);
    await mockBackends(page);
    const release = await holdBundle(page);
    await page.goto(path, { waitUntil: 'commit' });
    const row = `#${mount} [data-testid="job-row-title"]`;
    await tag(page, row);
    release();
    await islandReady(page, mount);
    expect(await stillTagged(page, row)).toBe(true);
    expect(errors.filter((e) => MISMATCH.test(e))).toEqual([]);
  });
}

test('job page: the server article (and its heading) stays; the island adds the actions', async ({ page }) => {
  // A job page is rendered on the fixture clock (E2E_NOW); pin the island's
  // to it, or the listing reads as closed once its fixture deadline passes
  // in real time. (List pages render on the real clock on both sides.)
  await page.clock.setFixedTime(new Date(NOW));
  const errors = collectErrors(page);
  await mockBackends(page);
  const release = await holdBundle(page);
  await page.goto(`/jobs/${JOBS[0].slug}/`, { waitUntil: 'commit' });
  await tag(page, '#mount-job-detail h1');
  await tag(page, '#mount-job-detail .prose-job');
  // Before the bundle: a plain link that works without JavaScript.
  await page.locator('#mount-job-detail [data-slot="apply-bar"]').waitFor({ state: 'attached' });
  await expect(page.locator('#mount-job-detail aside a[data-testid="apply-button"]')).toHaveCount(1);
  release();
  await islandReady(page, 'mount-job-detail');

  expect(await stillTagged(page, '#mount-job-detail h1')).toBe(true);
  expect(await stillTagged(page, '#mount-job-detail .prose-job')).toBe(true);
  await expect(page.locator('#mount-job-detail h1')).toHaveCount(1);
  // The island's parts are in the article's slots.
  const card = page.locator('#mount-job-detail [data-slot="apply-card"]');
  await expect(card.locator('a[data-testid="apply-button"]')).toHaveCount(1);
  await expect(card.locator('button[data-testid="apply-button"]')).toHaveCount(0);
  await expect(card.locator('[data-testid="apply-save-prompt"]')).toHaveCount(1);
  // (CSS locators: the card is hidden on phones and the bar on desktops.)
  await expect(card.locator('button', { hasText: 'Save' })).toHaveCount(1);
  const bar = page.locator('#mount-job-detail [data-slot="apply-bar"]');
  await expect(bar.locator('a[data-testid="apply-button"]')).toHaveCount(1);
  await expect(bar.locator('[data-testid="apply-save-prompt"]')).toHaveCount(1);
  await expect(bar.locator('button[aria-label="Ask about this job"]')).toHaveCount(1);
  // DescriptionBody's outline pass ran on the server's description.
  await expect(page.locator('#mount-job-detail .prose-job h2', { hasText: 'The role entails' })).toHaveCount(1);
  expect(errors.filter((e) => MISMATCH.test(e))).toEqual([]);
});

test('another listing type: the island replaces the server article with its richer view', async ({ page }) => {
  await mockBackends(page);
  await page.goto(`/scholarships/${SCHOLARSHIP_SLUG}/`);
  await islandReady(page, 'mount-scholarship-detail');
  await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('DAAD Masters Scholarship 2027');
  await expect(page.locator('[data-ssr="job"]')).toBeHidden();
});

// Pages are drawn once for everyone, with the days counted in UTC. The
// fixture clock is 09:00 UTC, which is still the day before in Honolulu.
test.describe('a reader on another calendar day than the server', () => {
  test.use({ timezoneId: 'Pacific/Honolulu' });

  test('job page: the closing date is the same, the days left are theirs', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    const errors = collectErrors(page);
    await mockBackends(page);
    const release = await holdBundle(page);
    await page.goto(`/jobs/${LAST_DAY_SLUG}/`, { waitUntil: 'commit' });
    const timeline = page.locator('#mount-job-detail [data-slot="timeline"] [role="group"]');
    await expect(timeline).toHaveAttribute('aria-label', /Closes today, closes 29 Nov$/);
    release();
    await islandReady(page, 'mount-job-detail');
    await expect(timeline).toHaveAttribute('aria-label', /1 day left, closes 29 Nov$/);
    expect(errors.filter((e) => MISMATCH.test(e))).toEqual([]);
  });
});
