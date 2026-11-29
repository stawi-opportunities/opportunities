import { expect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS } from '../fixtures/data.mjs';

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
