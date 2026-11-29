import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { OTHER_KINDS } from '../fixtures/data.mjs';

// Scholarships, tenders, deals and funding are listing types like jobs: each
// has a list page and detail pages built from the same templates and filters.
const TYPES = [
  { kind: 'scholarship', path: '/scholarships/', heading: 'Scholarships' },
  { kind: 'tender', path: '/tenders/', heading: 'Tenders' },
  { kind: 'deal', path: '/deals/', heading: 'Deals' },
  { kind: 'funding', path: '/funding/', heading: 'Funding' },
] as const;

for (const t of TYPES) {
  const item = OTHER_KINDS.find((x: { kind: string }) => x.kind === t.kind);

  test(`${t.path} lists ${t.kind} listings and links to their detail pages`, async ({ page, request }) => {
    const res = await request.get(t.path, { maxRedirects: 0 });
    expect(res.status()).toBe(200);

    await mockBackends(page);
    await page.goto(t.path);
    await expect(page.getByRole('heading', { level: 1, name: t.heading })).toBeVisible();
    // Server-rendered with kind=<type>: the row is in the HTML.
    const row = page.getByRole('link', { name: item.title });
    await expect(row).toHaveAttribute('href', `${t.path}${item.slug}/`);
    await islandReady(page, 'mount-listing');
    // Only this type is listed.
    await expect(page.getByTestId('job-row-title')).toHaveCount(1);

    await row.click();
    await expect(page).toHaveURL(new RegExp(`${t.path}${item.slug}/$`));
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(item.title);
    await expect(
      page.getByRole('navigation', { name: 'Breadcrumb' }).getByRole('link', { name: t.heading })
    ).toHaveAttribute('href', t.path);
  });

  test(`${t.path} with no match shows a calm empty state with a way out`, async ({ page }) => {
    await mockBackends(page);
    await page.goto(`${t.path}?q=zzqxqzzqx`);
    const empty = page.getByTestId('search-no-results');
    await expect(empty).toContainText('Nothing matches “zzqxqzzqx” yet');
    await expect(empty.getByRole('link', { name: `Browse all ${t.heading.toLowerCase()}` })).toHaveAttribute('href', t.path);
  });
}

test('/jobs/ lists jobs only, server-rendered, with no first-page request or stray preload', async ({ page }) => {
  const warnings: string[] = [];
  page.on('console', (m) => {
    if (/preload/i.test(m.text())) warnings.push(m.text());
  });
  const calls = await mockBackends(page);
  await page.goto('/jobs/');
  await islandReady(page, 'mount-listing');
  await page.waitForLoadState('networkidle');
  const hrefs = await page.locator('[data-testid="listing-results"] a').evaluateAll((as) => as.map((a) => a.getAttribute('href')!));
  expect(hrefs.length).toBeGreaterThan(0);
  expect(hrefs.every((h) => h.startsWith('/jobs/'))).toBe(true);
  expect(calls.filter((c) => c.startsWith('/opportunities/api/search?'))).toEqual([]);
  expect(warnings).toEqual([]);
});

test('category pages for any slug load the listing shell, curated ones keep their own page', async ({ request }) => {
  const shell = await (await request.get('/categories/healthcare-but-not-curated/', { maxRedirects: 0 })).text();
  expect(shell).toMatch(/data-category-from-path/);
  const curated = await (await request.get('/categories/programming/', { maxRedirects: 0 })).text();
  expect(curated).toMatch(/<link rel="?canonical"? href="?https:\/\/stawicv\.com\/categories\/programming\/"?/);
  expect(curated).toMatch(/data-category="?programming"?/);
});
