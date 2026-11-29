import { expect, test } from '../support/test';
import { islandReady, mockBackends } from '../support/mock';

// List pages are server-rendered with the real island components (see
// functions/_lib/lists.ts): the rows are in the HTML, the island's first
// render reuses the server's data (no request), and nothing shifts.
const PAGES = [
  { path: '/jobs/', seeded: /\/api\/search\?/ },
  { path: '/scholarships/', seeded: /\/api\/search\?/ },
  { path: '/categories/healthcare/', seeded: /\/api\/categories/ },
  { path: '/categories/education/?kind=scholarship', seeded: /\/api\/categories/ },
  { path: '/l/ke/', seeded: /\/api\/feed\?/ },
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
    await islandReady(page, p.path.startsWith('/categories/') ? 'mount-category-page' : p.path.startsWith('/l/') ? 'mount-locale-shard' : 'mount-job-list');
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
  await expect(page.getByRole('heading', { level: 1, name: 'All jobs' })).toBeVisible();
  await expect(page.getByTestId('job-row-title').first()).toHaveText('Enterprise Project Manager');
  await ctx.close();
});

test('a deep link to page 2 is server-rendered too, and paging continues client-side', async ({ page }) => {
  const calls = await mockBackends(page);
  await page.goto('/jobs/');
  await islandReady(page, 'mount-job-list');
  await page.getByRole('button', { name: 'Next →' }).first().click();
  await expect(page.getByText('Page 2 of 3').first()).toBeVisible();
  const deep = page.url();
  expect(calls.filter((c) => c.startsWith('/opportunities/api/search?'))).toHaveLength(1);
  const res = await page.request.get(deep);
  expect(await res.text()).toMatch(/Page <!-- -->2/);
});

test('tracking params share the cached list page; island params do not', async ({ request, viewport }) => {
  test.skip(!!process.env.BASE_URL || (viewport?.width ?? 0) < 768, 'local fixture API only, once per run');
  const apiPort = Number(process.env.FIXTURE_API_PORT || 8790);
  const hits = async () =>
    ((await (await fetch(`http://127.0.0.1:${apiPort}/__hits`)).json()) as { hits: number }).hits;

  await request.get('/tenders/?utm_source=whatsapp');
  const after1 = await hits();
  await request.get('/tenders/?utm_source=x&fbclid=y');
  expect(await hits()).toBe(after1); // served from the edge cache

  await request.get('/tenders/?kind=deal&cursor=zz');
  expect(await hits()).toBeGreaterThan(after1); // a different page: rendered
});
