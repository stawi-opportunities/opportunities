import { expect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { LONG_TITLE } from '../fixtures/data.mjs';

test.describe('search page', () => {
  test('no query: latest jobs with a prompt, every row a job link', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/');
    await expect(page.getByRole('heading', { name: 'Latest jobs' })).toBeVisible();
    await expect(page.getByText('Search by job title, skill or company')).toBeVisible();
    await expect(page.getByTestId('job-row-title').first()).toBeVisible();
    const hrefs = await page.locator('#mount-search a[href^="/jobs/"]').evaluateAll((as) =>
      as.map((a) => a.getAttribute('href'))
    );
    expect(hrefs.length).toBeGreaterThanOrEqual(5);
  });

  test('?q= is sent to the feed and only matching rows show', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/search/?q=nurse');
    await expect(page.getByRole('heading', { name: 'Results for “nurse”' })).toBeVisible();
    const titles = page.getByTestId('job-row-title');
    await expect(titles).toHaveCount(1);
    await expect(titles.first()).toHaveText('Registered Nurse');
    expect(calls.some((c) => c.startsWith('/opportunities/api/feed?') && c.includes('q=nurse'))).toBe(
      true
    );
    await expect(page.getByRole('status')).toContainText('1 job');
  });

  test('typing a query updates the URL and the results', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/');
    await page.getByRole('searchbox', { name: /search jobs/i }).fill('data analyst');
    await page.getByRole('button', { name: /^search$/i }).click();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Data Analyst']);
    expect(new URL(page.url()).searchParams.get('q')).toBe('data analyst');
  });

  test('a query with no hits shows the no-results state and its exits work', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=zzqxqzzqx');
    const empty = page.getByTestId('search-no-results');
    await expect(empty).toContainText('No jobs match “zzqxqzzqx”.');
    await expect(page.getByTestId('job-row-title')).toHaveCount(0);
    await expect(page.getByRole('status')).toHaveText('No jobs match “zzqxqzzqx”.');
    await expect(empty.getByRole('link', { name: 'Browse all jobs' })).toHaveAttribute(
      'href',
      '/jobs/'
    );
    await empty.getByRole('button', { name: 'Clear filters' }).click();
    await expect(page.getByTestId('job-row-title').first()).toBeVisible();
    expect(new URL(page.url()).searchParams.get('q')).toBeNull();
  });

  test('?country= is a filter: feed is asked for that country, other countries hidden', async ({
    page,
  }) => {
    const calls = await mockBackends(page);
    await page.goto('/search/?country=UG');
    await expect(page.getByRole('heading', { name: 'Jobs in Uganda' })).toBeVisible();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Registered Nurse']);
    expect(calls.some((c) => c.includes('/api/feed?') && c.includes('country=UG'))).toBe(true);
  });

  test('no hits in one country offers searching all countries', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=analyst&country=UG');
    const empty = page.getByTestId('search-no-results');
    await expect(empty).toContainText('No jobs match “analyst”.');
    await empty.getByRole('button', { name: 'Search all countries' }).click();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Data Analyst']);
    expect(new URL(page.url()).searchParams.get('country')).toBeNull();
    expect(new URL(page.url()).searchParams.get('q')).toBe('analyst');
  });
});

test.describe('phone layout', () => {
  test.skip(({ viewport }) => (viewport?.width ?? 0) > 400, 'phone viewport only');

  for (const path of ['/search/', '/search/?q=it+officer', '/jobs/', '/l/ke/']) {
    test(`${path} does not overflow 390px and shows whole titles`, async ({ page }) => {
      await mockBackends(page);
      await page.goto(path);
      await expect(page.getByTestId('job-row-title').first()).toBeVisible();
      const width = await page.evaluate(() => document.documentElement.scrollWidth);
      expect(width).toBeLessThanOrEqual(390);
      // Titles wrap instead of being cut with an ellipsis.
      const clipped = await page.getByTestId('job-row-title').evaluateAll((els) =>
        els.filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent)
      );
      expect(clipped).toEqual([]);
    });
  }

  test('the long title is readable in full on /search/', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=it+officer');
    const title = page.getByTestId('job-row-title').filter({ hasText: 'IT OFFICER' });
    await expect(title).toHaveText(LONG_TITLE);
    const box = await title.boundingBox();
    expect(box && box.x + box.width).toBeLessThanOrEqual(390);
  });
});
