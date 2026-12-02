import { expect, test } from '../support/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, REMOTEOK_LISTING_URL, REMOTEOK_SLUG } from '../fixtures/data.mjs';

const JOB = JOBS[3]; // Data Analyst: salary + contract chips

test('without JavaScript the job is readable: title, facts, description', async ({ browser }) => {
  const ctx = await browser.newContext({ javaScriptEnabled: false });
  const page = await ctx.newPage();
  await page.goto(`/jobs/${JOB.slug}/`);
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(JOB.title);
  await expect(page.getByText('Safaricom', { exact: true })).toBeVisible();
  await expect(page.getByText('Contract', { exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Job description' })).toContainText('The role entails');
  await ctx.close();
});

test('React takes over the server-rendered page without moving it (CLS)', async ({ page }) => {
  await page.addInitScript(() => {
    (window as unknown as { __cls: number }).__cls = 0;
    new PerformanceObserver((list) => {
      for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean }[]) {
        if (!e.hadRecentInput) (window as unknown as { __cls: number }).__cls += e.value;
      }
    }).observe({ type: 'layout-shift', buffered: true });
  });
  const calls = await mockBackends(page);
  await page.goto(`/jobs/${JOB.slug}/`);
  // Hydrated: the related rail (client-only) has loaded.
  await expect(page.getByRole('region', { name: 'Similar jobs' })).toBeVisible();
  await page.waitForLoadState('networkidle');
  const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
  expect(cls).toBeLessThan(0.05);
  // The embedded snapshot seeded React: no client re-fetch of the listing itself.
  expect(calls.filter((c) => c === `/opportunities/api/opportunities/${JOB.slug}`)).toEqual([]);
  // One JobPosting only (the client no longer injects its own).
  expect(await page.locator('script[type="application/ld+json"]').evaluateAll((s) => s.map((x) => JSON.parse(x.textContent || '{}')['@type']).filter((t) => t === 'JobPosting').length)).toBe(1);
});

test('a RemoteOK listing credits RemoteOK with a followed link, signed out, with and without JavaScript', async ({ browser, page }) => {
  const expectCredit = async (p: typeof page) => {
    const credit = p.getByTestId('source-credit');
    await expect(credit).toHaveCount(1);
    await expect(credit).toBeVisible();
    await expect(credit).toHaveText('Source: RemoteOK');
    const link = credit.getByRole('link', { name: 'RemoteOK' });
    await expect(link).toHaveAttribute('href', REMOTEOK_LISTING_URL);
    // Followed: no nofollow, ugc, sponsored (or noreferrer) on the credit link.
    expect((await link.getAttribute('rel')) ?? '').not.toMatch(/nofollow|ugc|sponsored|noreferrer/);
  };

  const ctx = await browser.newContext({ javaScriptEnabled: false });
  const noJs = await ctx.newPage();
  await noJs.goto(`/jobs/${REMOTEOK_SLUG}/`);
  await expectCredit(noJs);
  await ctx.close();

  await mockBackends(page);
  await page.goto(`/jobs/${REMOTEOK_SLUG}/`);
  await expect(page.getByRole('region', { name: 'Similar jobs' })).toBeVisible();
  await expectCredit(page);
});

test('a listing without a source credit shows none', async ({ page }) => {
  await mockBackends(page);
  await page.goto(`/jobs/${JOB.slug}/`);
  await expect(page.getByRole('region', { name: 'Similar jobs' })).toBeVisible();
  await expect(page.getByTestId('source-credit')).toHaveCount(0);
});
