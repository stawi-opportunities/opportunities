import { expect, test } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { OTHER_KINDS } from '../fixtures/data.mjs';

// Scholarships, tenders, deals and funding are listing types like jobs: each
// has a working list page and detail pages built from the same templates.
const TYPES = [
  { kind: 'scholarship', path: '/scholarships/', heading: 'All scholarships' },
  { kind: 'tender', path: '/tenders/', heading: 'All tenders' },
  { kind: 'deal', path: '/deals/', heading: 'All deals' },
  { kind: 'funding', path: '/funding/', heading: 'All funding' },
] as const;

for (const t of TYPES) {
  const item = OTHER_KINDS.find((x: { kind: string }) => x.kind === t.kind);

  test(`${t.path} lists ${t.kind} listings and links to their detail pages`, async ({ page, request }) => {
    const res = await request.get(t.path, { maxRedirects: 0 });
    expect(res.status()).toBe(200);

    const calls = await mockBackends(page);
    await page.goto(t.path);
    await expect(page.getByRole('heading', { level: 1, name: t.heading })).toBeVisible();
    const row = page.getByRole('link', { name: new RegExp(item.title) });
    await expect(row).toHaveAttribute('href', `${t.path}${item.slug}/`);
    void calls; // first page is server-rendered with ?kind=; no client request
    // Only this type is listed.
    await expect(page.getByTestId('job-row-title')).toHaveCount(1);

    await islandReady(page, 'mount-job-list');
    await row.click();
    await expect(page).toHaveURL(new RegExp(`${t.path}${item.slug}/$`));
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(item.title);
    await expect(
      page.getByRole('navigation', { name: 'Breadcrumb' }).getByRole('link', { name: /^[A-Z]/ }).nth(1)
    ).toHaveAttribute('href', t.path);
  });
}

test('/jobs/ lists jobs only', async ({ page }) => {
  await mockBackends(page);
  await page.goto('/jobs/');
  await expect(page.getByTestId('job-row-title').first()).toBeVisible();
  const hrefs = await page.locator('#mount-job-list li a').evaluateAll((as) => as.map((a) => a.getAttribute('href')!));
  expect(hrefs.length).toBeGreaterThan(0);
  expect(hrefs.every((h) => h.startsWith('/jobs/'))).toBe(true);
});

test('category pages for any slug load the category shell, not the index', async ({ request }) => {
  const res = await request.get('/categories/healthcare/', { maxRedirects: 0 });
  expect(res.status()).toBe(200);
  const html = await res.text();
  expect(html).toMatch(/id="?mount-category-page"?[ >]/);
  expect(html).not.toMatch(/id="?mount-category-index"?[ >]/);
});

test('curated category pages keep their own page (rules run before static files)', async ({ request }) => {
  const res = await request.get('/categories/programming/', { maxRedirects: 0 });
  expect(res.status()).toBe(200);
  const html = await res.text();
  expect(html).toMatch(/<link rel="?canonical"? href="?https:\/\/opportunities\.stawi\.org\/categories\/programming\/"?/);
});

test('the first list page needs no API request (server-rendered) and has no stray preload', async ({ page }) => {
  const warnings: string[] = [];
  page.on('console', (m) => {
    if (/preload/i.test(m.text())) warnings.push(m.text());
  });
  const calls = await mockBackends(page);
  await page.goto('/jobs/');
  await expect(page.getByTestId('job-row-title').first()).toBeVisible();
  await page.waitForLoadState('networkidle');
  expect(calls.filter((c) => c.startsWith('/opportunities/api/search?'))).toEqual([]);
  expect(warnings).toEqual([]);
});
