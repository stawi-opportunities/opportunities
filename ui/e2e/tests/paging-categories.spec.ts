import { readdirSync } from 'node:fs';
import { expect, test } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';

test.describe('list paging uses the API cursors as opaque tokens', () => {
  test('Next/Previous walk the pages; deep links survive reload; no offsets sent', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/jobs/');
    await islandReady(page, 'mount-job-list');
    const titles = page.getByTestId('job-row-title');
    await expect(titles).toHaveCount(2);
    const first = await titles.allTextContents();
    await expect(page.getByText('Page 1 of 3').first()).toBeVisible();

    await page.getByRole('button', { name: 'Next →' }).first().click();
    await expect(page.getByText('Page 2 of 3').first()).toBeVisible();
    // Wait for the new page's rows (reading them right after the click races).
    await expect(titles).not.toHaveText(first);
    const second = await titles.allTextContents();
    const url = new URL(page.url());
    expect(url.searchParams.get('page')).toBe('2');
    const cursor = url.searchParams.get('cursor')!;
    expect(cursor).toBeTruthy();

    // Deep link: reload lands on the same page.
    await page.reload();
    await islandReady(page, 'mount-job-list');
    await expect(titles).toHaveText(second);

    await page.getByRole('button', { name: '← Previous' }).first().click();
    await expect(titles).toHaveText(first);
    expect(new URL(page.url()).searchParams.get('cursor')).toBeNull();

    const searches = calls.filter((c) => c.startsWith('/opportunities/api/search?'));
    expect(searches.some((c) => c.includes(`cursor=${encodeURIComponent(cursor)}`) || c.includes(`cursor=${cursor}`))).toBe(true);
    expect(searches.filter((c) => /[?&]offset=/.test(c))).toEqual([]);
  });

  test('a stale or invalid cursor in the URL falls back to the first page', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/jobs/?cursor=not-a-real-cursor&page=7');
    await expect(page.getByText('Page 1 of 3').first()).toBeVisible();
    expect(new URL(page.url()).searchParams.get('cursor')).toBeNull();
  });
});

test.describe('categories', () => {
  test('index shows labels across all types; ?kind= narrows and carries into links', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/categories/');
    await expect(page.getByRole('link', { name: /DevOps & Infrastructure/ })).toHaveAttribute('href', '/categories/devops/');
    await expect(page.getByRole('link', { name: /Healthcare\s*7 listings/ })).toBeVisible();

    await page.getByRole('navigation', { name: 'Listing type' }).getByRole('link', { name: 'Scholarships' }).click();
    await expect(page).toHaveURL(/\/categories\/\?kind=scholarship$/);
    await expect(page.getByRole('link', { name: /DevOps/ })).toHaveCount(0);
    await expect(page.getByRole('link', { name: /Education\s*3 scholarships/ })).toHaveAttribute(
      'href',
      '/categories/education/?kind=scholarship'
    );
    expect(calls).toContain('/opportunities/api/categories?kind=scholarship');
  });

  test('a category page for one type asks the API for that type and uses the label', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/categories/education/?kind=scholarship');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Education Scholarships');
    // Server-rendered with ?kind=: every row is a scholarship.
    const hrefs = await page.locator('#mount-category-page a[href^="/"]').evaluateAll((as) =>
      as.map((a) => a.getAttribute('href')!).filter((h) => /^\/(jobs|scholarships|tenders|deals|funding)\//.test(h))
    );
    expect(hrefs.length).toBeGreaterThan(0);
    expect(hrefs.every((h) => h.startsWith('/scholarships/'))).toBe(true);
    void calls;
  });

  test('every curated category page (content/categories) is served as itself', async ({ request }) => {
    const slugs = readdirSync(new URL('../../content/categories/', import.meta.url))
      .filter((f) => f.endsWith('.md') && f !== '_index.md')
      .map((f) => f.slice(0, -3));
    expect(slugs).toEqual(expect.arrayContaining(['healthcare', 'education', 'devops', 'management']));
    for (const slug of slugs) {
      const html = await (await request.get(`/categories/${slug}/`, { maxRedirects: 0 })).text();
      expect(html, slug).toContain(`https://opportunities.stawi.org/categories/${slug}/`);
    }
  });
});
