import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { FIXTURE_PAGE, LONG_TITLE } from '../fixtures/data.mjs';

const status = (page: import('@playwright/test').Page) => page.getByTestId('listing-status');

test.describe('search and lists', () => {
  test('no query: every job, newest first, each row a job link', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Find your next job.');
    await expect(status(page)).toHaveText('5 jobs');
    const hrefs = await page.locator('[data-testid="listing-results"] a').evaluateAll((as) =>
      as.map((a) => a.getAttribute('href'))
    );
    // One page of the fixture's page size.
    expect(hrefs).toHaveLength(FIXTURE_PAGE);
    expect(hrefs.every((h) => h?.startsWith('/jobs/'))).toBe(true);
  });

  test('?q= is server-rendered with only matching rows; the island needs no first request', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/search/?q=nurse');
    await expect(page.getByTestId('job-row-title')).toHaveText(['Registered Nurse']);
    await expect(status(page)).toHaveText('1 job for “nurse”');
    await islandReady(page, 'mount-listing');
    expect(calls.filter((c) => c.startsWith('/opportunities/api/search?'))).toEqual([]);
  });

  test('the search form updates the URL and the results', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/jobs/');
    await page.getByRole('searchbox', { name: 'What' }).fill('data analyst');
    await page.getByRole('button', { name: 'Search', exact: true }).click();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Data Analyst']);
    expect(new URL(page.url()).searchParams.get('q')).toBe('data analyst');
    // Back returns to the unfiltered list.
    await page.goBack();
    await expect(status(page)).toHaveText('5 jobs');
  });

  test('no hits: says so, and the exits work', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=zzqxqzzqx');
    const empty = page.getByTestId('search-no-results');
    await expect(empty).toContainText('Nothing matches “zzqxqzzqx” yet');
    await expect(status(page)).toHaveText('No jobs match “zzqxqzzqx”.');
    await expect(empty.getByRole('link', { name: 'Browse all jobs' })).toHaveAttribute('href', '/jobs/');
    await empty.getByRole('button', { name: 'Clear search and filters' }).click();
    await expect(status(page)).toHaveText('5 jobs');
    expect(new URL(page.url()).searchParams.get('q')).toBeNull();
  });

  test('no hits in one country offers searching all countries', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=analyst&country=UG');
    const empty = page.getByTestId('search-no-results');
    await empty.getByRole('button', { name: 'Search all countries' }).click();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Data Analyst']);
    expect(new URL(page.url()).searchParams.get('country')).toBeNull();
    expect(new URL(page.url()).searchParams.get('q')).toBe('analyst');
  });

  test('a country page always filters to its country', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/l/ug/');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Jobs in Uganda.');
    // Server-rendered with country=UG.
    await expect(page.getByTestId('job-row-title')).toHaveText(['Registered Nurse']);
    // The fixed filter is not offered as a removable chip.
    await expect(page.getByRole('button', { name: /Remove filter: Uganda/ })).toHaveCount(0);
  });

  test('desktop: a filter chip narrows the list and is removable', async ({ page, viewport }) => {
    test.skip((viewport?.width ?? 0) < 1024, 'sidebar filters are desktop only');
    await mockBackends(page);
    await page.goto('/jobs/');
    const filters = page.getByRole('complementary', { name: 'Filters' });
    await filters.getByRole('link', { name: /^Part-time/ }).click();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Registered Nurse']);
    expect(new URL(page.url()).searchParams.get('employment_type')).toBe('part_time');
    await expect(filters.getByRole('link', { name: /^Part-time/ })).toHaveAttribute('aria-current', 'true');
    await page.getByRole('link', { name: 'Remove filter: Part-time' }).click();
    await expect(status(page)).toHaveText('5 jobs');
  });
});

test.describe('phone layout', () => {
  test.skip(({ viewport }) => (viewport?.width ?? 0) > 400, 'phone viewport only');

  for (const path of ['/search/', '/search/?q=it+officer', '/jobs/', '/l/ke/', '/?force=1']) {
    test(`${path} does not overflow 390px and shows whole titles`, async ({ page }) => {
      await mockBackends(page);
      await page.goto(path);
      await expect(page.getByTestId('job-row-title').first()).toBeVisible();
      const width = await page.evaluate(() => document.documentElement.scrollWidth);
      expect(width).toBeLessThanOrEqual(390);
      const clipped = await page.getByTestId('job-row-title').evaluateAll((els) =>
        els.filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.textContent)
      );
      expect(clipped).toEqual([]);
    });
  }

  test('the long title is readable in full', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/search/?q=it+officer');
    const title = page.getByTestId('job-row-title').filter({ hasText: 'IT Officer' });
    await expect(title).toHaveText(
      'IT Officer – Software Development & Digital Transformation (Enterprise-Resource-Planning-and-Integration-Specialist)'
    );
    expect(LONG_TITLE.toLowerCase()).toBe((await title.textContent())!.toLowerCase());
    const box = await title.boundingBox();
    expect(box && box.x + box.width).toBeLessThanOrEqual(390);
  });

  test('filters open in a sheet that traps focus and shows the count', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/jobs/');
    await page.getByRole('button', { name: 'Filters' }).click();
    const sheet = page.getByRole('dialog', { name: 'Filters' });
    await expect(sheet).toBeVisible();
    await sheet.getByRole('link', { name: /^Uganda/ }).click();
    await expect(sheet.getByRole('button', { name: 'Show 1 job' })).toBeVisible();
    // Choosing a filter keeps focus on it (the trap must not jump back to Close).
    await expect(sheet.getByRole('link', { name: /^Uganda/ })).toBeFocused();
    await sheet.getByRole('button', { name: 'Show 1 job' }).click();
    await expect(sheet).toBeHidden();
    await expect(page.getByTestId('job-row-title')).toHaveText(['Registered Nurse']);
    expect(new URL(page.url()).searchParams.get('country')).toBe('UG');
    await expect(page.getByRole('button', { name: 'Filters (1)' })).toBeFocused();

    await page.getByRole('button', { name: 'Filters (1)' }).click();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog', { name: 'Filters' })).toBeHidden();
  });
});
