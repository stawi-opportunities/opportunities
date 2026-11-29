import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';

// List pages are server-rendered with the real island components (see
// functions/_lib/lists.ts): the rows are in the HTML, the island's first
// render reuses the server's data (no request), and nothing shifts.
const PAGES = [
  { path: '/jobs/', seeded: /\/api\/search\?/ },
  { path: '/scholarships/', seeded: /\/api\/search\?/ },
  { path: '/categories/healthcare/', seeded: /\/api\/search\?/ },
  { path: '/categories/education/?kind=scholarship', seeded: /\/api\/search\?/ },
  { path: '/l/ke/', seeded: /\/api\/search\?/ },
];

for (const p of PAGES) {
  test(`${p.path}: rows are in the HTML`, async ({ request, viewport }) => {
    test.skip((viewport?.width ?? 0) < 768, 'HTTP only: once per run');
    const res = await request.get(p.path, { maxRedirects: 0 });
    expect(res.status()).toBe(200);
    const html = await res.text();
    expect((html.match(/data-testid="?job-row-title"?/g) ?? []).length).toBeGreaterThan(0);
    expect(html).toMatch(/id="?ssr-state-mount-[a-z-]+"?/);
    expect(html).not.toMatch(/<link rel="?preload"? as="?fetch"?/);
    // Crawlable: real links to listing pages.
    expect(html).toMatch(/href="?\/(jobs|scholarships|tenders|deals|funding)\/[^"/ ]+\/"?/);
  });

  test(`${p.path}: island takes over with no request for its first page and no shift`, async ({ page }) => {
    await page.addInitScript(() => {
      (window as unknown as { __cls: number }).__cls = 0;
      new PerformanceObserver((list) => {
        for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean }[]) {
          if (!e.hadRecentInput) (window as unknown as { __cls: number }).__cls += e.value;
        }
      }).observe({ type: 'layout-shift', buffered: true });
    });
    const calls = await mockBackends(page);
    await page.goto(p.path);
    await expect(page.getByTestId('job-row-title').first()).toBeVisible();
    await islandReady(page, 'mount-listing');
    await page.waitForLoadState('networkidle');
    const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
    expect(cls).toBeLessThan(0.05);
    expect(calls.filter((c) => p.seeded.test(c))).toEqual([]);
  });
}

test('without JavaScript /jobs/ lists the first page of jobs', async ({ browser }) => {
  const ctx = await browser.newContext({ javaScriptEnabled: false });
  const page = await ctx.newPage();
  await page.goto('/jobs/');
  await expect(page.getByRole('heading', { level: 1, name: 'Every open job, checked this morning.' })).toBeVisible();
  await expect(page.getByTestId('job-row-title').first()).toHaveText('Enterprise Project Manager');
  await ctx.close();
});

test('a deep link to page 2 is server-rendered too, and paging continues client-side', async ({ page }) => {
  const calls = await mockBackends(page);
  await page.goto('/jobs/');
  await islandReady(page, 'mount-listing');
  await page.getByRole('link', { name: 'Next page' }).click();
  await expect(page.getByTestId('page-of')).toHaveText('Page 2 of 3');
  const deep = page.url();
  expect(calls.filter((c) => c.startsWith('/opportunities/api/search?'))).toHaveLength(1);
  const res = await page.request.get(deep);
  expect(await res.text()).toMatch(/Page <span[^>]*>2<\/span>/);
});

test('tracking params share the cached list page; island params do not', async ({ request, viewport }) => {
  test.skip(!!process.env.BASE_URL || (viewport?.width ?? 0) < 768, 'local fixture API only, once per run');
  const apiPort = Number(process.env.FIXTURE_API_PORT || 8790);
  // Count only this run's renders: a valid cursor (fixture format k:<offset>) no
  // other test or repeat uses, so parallel workers do not count.
  const run = Buffer.from(`k:${1_000_000 + Math.floor(Math.random() * 1e9)}`).toString('base64url');
  const hits = async (...match: string[]) =>
    (
      (await (
        await fetch(`http://127.0.0.1:${apiPort}/__hits?${match.map((m) => `match=${encodeURIComponent(m)}`).join('&')}`)
      ).json()) as { hits: number }
    ).hits;

  await request.get(`/tenders/?cursor=${run}&utm_source=whatsapp`);
  const after1 = await hits(run);
  expect(after1).toBeGreaterThan(0);
  await request.get(`/tenders/?utm_source=x&cursor=${run}&fbclid=y`);
  expect(await hits(run)).toBe(after1); // served from the edge cache

  await request.get(`/tenders/?cursor=${run}&kind=deal`);
  expect(await hits(run)).toBeGreaterThan(after1); // a different cache key: rendered again
});

// Search and filter params are part of the render (and the edge-cache key):
// without JavaScript the HTML already holds the filtered rows.
for (const c of [
  { path: '/jobs/?q=nurse', first: 'Registered Nurse' },
  { path: '/jobs/?country=NG', first: 'Support Engineer' },
]) {
  test(`without JavaScript ${c.path} lists the matching jobs`, async ({ browser }) => {
    const ctx = await browser.newContext({ javaScriptEnabled: false });
    const page = await ctx.newPage();
    // The unfiltered page first, so a cache key that ignored the param would serve it.
    await page.goto('/jobs/');
    await page.goto(c.path);
    await expect(page.getByTestId('job-row-title').first()).toHaveText(c.first);
    await expect(page.getByTestId('job-row-title').filter({ hasText: 'Enterprise Project Manager' })).toHaveCount(0);
    await ctx.close();
  });
}

test('without JavaScript a category page is headed with the category name', async ({ browser }) => {
  const ctx = await browser.newContext({ javaScriptEnabled: false });
  const page = await ctx.newPage();
  await page.goto('/categories/media_production/');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Media Production jobs');
  await expect(page.getByRole('navigation', { name: 'Breadcrumb' }).locator('[aria-current="page"]')).toHaveText(
    'Media Production'
  );
  await expect(page).toHaveTitle(/^Media Production jobs ·/);
  await ctx.close();
});

test('a slug no category can have is a 404', async ({ request }) => {
  for (const path of ['/categories/%E0%A4%A/', '/categories/a%3Cb/']) {
    const res = await request.get(path, { maxRedirects: 0 });
    expect(res.status(), path).toBe(404);
    expect(res.headers()['x-robots-tag']).toBe('noindex');
  }
});
