import { readdirSync } from 'node:fs';
import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';

test.describe('list paging uses the API cursors as opaque tokens', () => {
  test('Next/Previous walk the pages; deep links survive reload; no offsets sent', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/jobs/');
    // The links are real hrefs (server-rendered); click them once the island owns them.
    await islandReady(page, 'mount-listing');
    const titles = page.getByTestId('job-row-title');
    await expect(titles).toHaveCount(2);
    const first = await titles.allTextContents();
    await expect(page.getByTestId('page-of')).toHaveText('Page 1 of 3');

    await page.getByRole('link', { name: 'Next page' }).click();
    await expect(page.getByTestId('page-of')).toHaveText('Page 2 of 3');
    await expect(titles).not.toHaveText(first);
    const second = await titles.allTextContents();
    const url = new URL(page.url());
    expect(url.searchParams.get('page')).toBe('2');
    const cursor = url.searchParams.get('cursor')!;
    expect(cursor).toBeTruthy();
    // The Next link is a real, crawlable URL for the following page.
    await expect(page.getByRole('link', { name: 'Next page' })).toHaveAttribute('href', /cursor=.+&page=3/);

    await page.reload();
    await expect(titles).toHaveText(second);

    await page.getByRole('link', { name: 'Previous page' }).click();
    await expect(titles).toHaveText(first);
    expect(new URL(page.url()).searchParams.get('cursor')).toBeNull();

    const searches = calls.filter((c) => c.startsWith('/opportunities/api/search?'));
    expect(searches.some((c) => c.includes(`cursor=${encodeURIComponent(cursor)}`) || c.includes(`cursor=${cursor}`))).toBe(true);
    expect(searches.filter((c) => /[?&]offset=/.test(c))).toEqual([]);
  });

  test('a stale or invalid cursor in the URL falls back to the first page', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/jobs/?cursor=not-a-real-cursor&page=7');
    await expect(page.getByTestId('page-of')).toHaveText('Page 1 of 3');
    expect(new URL(page.url()).searchParams.get('cursor')).toBeNull();
  });

  test('a bare ?page=N without a cursor is the first page', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/jobs/?page=9');
    await expect(page.getByTestId('page-of')).toHaveText('Page 1 of 3');
  });
});

test.describe('categories', () => {
  test('index: live categories per type; ?kind= narrows and carries into links', async ({ page }) => {
    const calls = await mockBackends(page);
    await page.goto('/categories/');
    const dir = page.getByTestId('category-directory');
    await expect(dir.getByRole('region', { name: 'Jobs by category' }).getByRole('link', { name: /^DevOps & Infrastructure/ })).toHaveAttribute(
      'href',
      '/categories/devops/'
    );
    await dir.getByRole('navigation', { name: 'Listing type' }).getByRole('link', { name: 'Scholarships' }).click();
    await expect(page).toHaveURL(/\/categories\/\?kind=scholarship$/);
    await expect(dir.getByRole('link', { name: /DevOps/ })).toHaveCount(0);
    await expect(dir.getByRole('link', { name: /^Education\s*3 scholarships/ })).toHaveAttribute(
      'href',
      '/categories/education/?kind=scholarship'
    );
    expect(calls).toContain('/opportunities/api/categories?kind=scholarship');
  });

  test('a category page for one type asks search for that type and category, and is named for both', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/categories/education/?kind=scholarship');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Education Scholarships');
    // Server-rendered with kind=scholarship&category=education: only that row.
    await expect(page.getByTestId('job-row-title')).toHaveText(['DAAD Masters Scholarship 2027']);
    await expect(page.getByRole('link', { name: 'DAAD Masters Scholarship 2027' })).toHaveAttribute('href', /^\/scholarships\//);
  });

  test('every curated category page (content/categories) is served as itself', async ({ request }) => {
    const slugs = readdirSync(new URL('../../content/categories/', import.meta.url))
      .filter((f) => f.endsWith('.md') && f !== '_index.md')
      .map((f) => f.slice(0, -3));
    expect(slugs).toEqual(expect.arrayContaining(['healthcare', 'education', 'devops', 'management']));
    for (const slug of slugs) {
      const html = await (await request.get(`/categories/${slug}/`, { maxRedirects: 0 })).text();
      expect(html, slug).toContain(`https://stawicv.com/categories/${slug}/`);
    }
  });
});
