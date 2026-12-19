import { expect, test } from '../support/test';
import { API, islandReady, mockBackends } from '../support/mock';

// The home page: one action, a photograph, and a pick of the visitor's own
// fresh jobs that functions/_lib/home.ts draws anew on every visit.

const titles = (html: string) => [...html.matchAll(/href="?\/jobs\/([^"/ >]+)\/"? class="?[^>]*group/g)].map((m) => m[1]!);

test('the hero has one action, Get Started, and no search form or CV upload', async ({ page }) => {
  await mockBackends(page);
  await page.goto('/');
  const hero = page.locator('#home-hero');
  await expect(hero.getByRole('link')).toHaveText(['Get Started']);
  await expect(hero.getByRole('link')).toHaveAttribute('href', '/login/?next=/onboarding/');
  const main = page.getByRole('main');
  await expect(main.getByRole('search')).toHaveCount(0);
  await expect(main.getByText(/upload your cv/i)).toHaveCount(0);
  // The same words further down, for the same thing.
  await expect(main.getByRole('link', { name: 'Get Started' })).toHaveCount(2);
  // Site search stays in the header.
  await expect(page.getByRole('banner').getByRole('link', { name: /search/i }).first()).toBeVisible();

  const photo = hero.getByRole('img');
  await expect(photo).toHaveAttribute('alt', /serves a customer/);
  expect(await photo.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0)).toBe(true);
});

test('the hero photo is under 80 KB on a phone and is fetched first', async ({ request }) => {
  const html = await (await request.get('/')).text();
  expect(html).toMatch(/<img[^>]*fetchpriority="?high/);
  for (const f of ['480.avif', '800.avif', '1200.avif', '480.webp', '800.webp', '800.jpg']) {
    const res = await request.get(`/images/home/cafe-counter-${f}`);
    expect(res.status(), f).toBe(200);
    expect((await res.body()).length, f).toBeLessThan(80_000);
  }
});

for (const [cc, heading] of [
  ['US', 'Fresh in the United States'],
  ['IN', 'Fresh in India'],
  ['KE', 'Fresh in Kenya'],
] as const) {
  test(`${cc}: the first HTML has eight jobs of that country, and the browser keeps them`, async ({ browser }) => {
    const ctx = await browser.newContext({ extraHTTPHeaders: { 'cf-ipcountry': cc }, locale: 'de-DE' });
    const page = await ctx.newPage();
    const calls = await mockBackends(page);
    await page.addInitScript(() => {
      (window as unknown as { __cls: number }).__cls = 0;
      new PerformanceObserver((list) => {
        for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean }[]) {
          if (!e.hadRecentInput) (window as unknown as { __cls: number }).__cls += e.value;
        }
      }).observe({ type: 'layout-shift', buffered: true });
    });
    const html = await (await page.goto('/'))!.text();
    await expect(page.locator('#fresh-h')).toHaveText(heading);
    await islandReady(page, 'mount-home-live-jobs');
    await page.waitForLoadState('networkidle');
    const links = page.locator('#mount-home-live-jobs li a');
    await expect(links).toHaveCount(8);
    const shown = await links.evaluateAll((as) => as.map((a) => a.getAttribute('href')!.split('/')[2]!));
    expect(titles(html)).toEqual(shown);
    expect(shown.every((s) => s.includes(`-${cc.toLowerCase()}f`))).toBe(true);
    expect(calls.filter((c) => c.includes('/api/feed'))).toEqual([]);
    expect(await page.evaluate(() => (window as unknown as { __cls: number }).__cls)).toBeLessThan(0.05);

    // The next visit: none of the same jobs.
    await page.reload();
    await expect(links).toHaveCount(8);
    const again = await links.evaluateAll((as) => as.map((a) => a.getAttribute('href')!.split('/')[2]!));
    expect(again.filter((s) => shown.includes(s))).toEqual([]);
    await ctx.close();
  });
}

test('each draw differs, is never shared by a cache, and repeats no job', async ({ request }) => {
  const picks = [];
  for (const seed of ['1', '2']) {
    const res = await request.get('/', { headers: { 'cf-ipcountry': 'US', 'x-e2e-seed': seed } });
    expect(res.headers()['cache-control']).toBe('private, no-cache');
    expect(res.headers()['etag']).toBeUndefined();
    const t = titles(await res.text());
    expect(new Set(t).size).toBe(8);
    picks.push(t.sort());
  }
  expect(picks[0]).not.toEqual(picks[1]);
});

test('a country with few new jobs shows them, then says the rest are from elsewhere', async ({ request }) => {
  const html = await (await request.get('/', { headers: { 'cf-ipcountry': 'DE' } })).text();
  expect(html).toContain('Fresh in Germany');
  expect(html).toContain('Also new around the world');
  const t = titles(html);
  expect(t).toHaveLength(8);
  expect(t.slice(0, 3).every((s) => s.includes('-def'))).toBe(true);
  expect(t.slice(3).some((s) => s.includes('-def'))).toBe(false);
});

test('an unknown country gets the world and is not told a country', async ({ request }) => {
  const html = await (await request.get('/', { headers: { 'cf-ipcountry': 'XX' } })).text();
  expect(html).toContain('Fresh around the world');
  expect(html).not.toContain('Nothing new in');
});

test('when the jobs cannot be fetched the page says so and offers another try', async ({ page }) => {
  await mockBackends(page);
  await page.route(`${API}/opportunities/api/feed*`, (r) => r.fulfill({ status: 502, json: {} }));
  // The page as the Function leaves it when the API is down: no jobs in it.
  await page.route('**/', async (r) => {
    if (r.request().resourceType() !== 'document') return r.fallback();
    const res = await r.fetch();
    const body = (await res.text()).replace(/<script type="application\/json" id="ssr-state-mount-home-live-jobs">[\s\S]*?<\/script>/, '');
    return r.fulfill({ response: res, body });
  });
  await page.goto('/');
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible({ timeout: 15_000 });
});

test('the site feed names the product', async ({ request }) => {
  const xml = await (await request.get('/index.xml')).text();
  expect(xml).toContain('<title>About Stawi CV</title>');
  expect(xml).not.toMatch(/\{\w+\}/);
});
