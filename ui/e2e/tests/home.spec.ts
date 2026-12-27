import { expect, test } from '../support/test';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';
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
  await expect(photo).toHaveAttribute('alt', /works on a laptop/);
  expect(await photo.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0)).toBe(true);
});

test('the hero photo set is complete, under 80 KB, and fetched first', async ({ request }) => {
  const html = await (await request.get('/')).text();
  expect(html).toMatch(/<img[^>]*fetchpriority="?high/);
  for (const f of [
    '480.avif',
    '800.avif',
    '1200.avif',
    '1600.avif',
    '480.webp',
    '800.webp',
    '1200.webp',
    '1600.webp',
    '800.jpg',
  ]) {
    const res = await request.get(`/images/home/madiang-online-${f}`);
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

    expect(await ctx.cookies()).toEqual([]);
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

/** Reads a page chunk by chunk: what had arrived, and when (ms). */
async function arrivals(url: string) {
  const start = performance.now();
  // Uncompressed: wrangler's local gzip holds a page back until it ends.
  const res = await fetch(url, { headers: { 'accept-encoding': 'identity' } });
  const dec = new TextDecoder();
  const chunks: { at: number; sofar: string }[] = [];
  let sofar = '';
  for await (const c of res.body as unknown as AsyncIterable<Uint8Array>) {
    sofar += dec.decode(c, { stream: true });
    chunks.push({ at: performance.now() - start, sofar });
  }
  return { html: sofar, when: (s: string) => chunks.find((c) => c.sofar.includes(s))?.at ?? Infinity };
}

test('a slow API never holds back the hero', async ({ baseURL, viewport }) => {
  test.skip(!!process.env.BASE_URL || (viewport?.width ?? 0) < 768, 'local fixture API only, once per run');
  // Fiji's jobs take 2 s (fixtures/data.mjs delay).
  const page = await arrivals(`${baseURL}/?country=FJ`);
  const hero = page.when('madiang-online-800.jpg');
  const jobs = page.when('job-row-title');
  test.info().annotations.push({ type: 'timing', description: `hero ${Math.round(hero)} ms, jobs ${Math.round(jobs)} ms` });
  console.log(`2 s API: hero ${Math.round(hero)} ms, jobs ${Math.round(jobs)} ms`);
  expect(page.when('Get Started')).toBeLessThan(1500);
  expect(hero).toBeLessThan(1500);
  expect(jobs).toBeGreaterThan(1900);
  expect(titles(page.html)).toHaveLength(8);
  expect(page.html).toContain('ssr-state-mount-home-live-jobs');
  expect(page.html.trimEnd()).toMatch(/<\/html>$/);
});

test('an API slower than the page waits leaves the jobs to the browser, with a line for no JavaScript', async ({ baseURL, viewport }) => {
  test.skip(!!process.env.BASE_URL || (viewport?.width ?? 0) < 768, 'local fixture API only, once per run');
  const page = await arrivals(`${baseURL}/?country=TO`);
  expect(page.html).toContain('Loading new jobs');
  expect(page.html).toMatch(/<noscript>\s*<p[^>]*>The newest jobs need JavaScript/);
  expect(page.html).not.toContain('ssr-state-mount-home-live-jobs');
  expect(page.html).toContain('data-country="TO"');
  // With jobs in the page there is no such line.
  expect((await arrivals(`${baseURL}/?country=US`)).html).not.toContain('The newest jobs need JavaScript');
});

test('the loading rows are as tall as real ones, so nothing jumps', async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
  await mockBackends(page);
  let release!: () => void;
  const gate = new Promise<void>((r) => (release = r));
  await page.route(`${API}/opportunities/api/feed*`, async (r) => {
    await gate;
    await r.fallback();
  });
  await page.goto('/?country=TO');
  const list = page.locator('#mount-home-live-jobs ul').first();
  // The list is replaced as the page hydrates, so keep the very reading that
  // was laid out: a second one can land between the two lists.
  const height = async () => {
    let h = 0;
    await expect
      .poll(async () => (h = (await list.boundingBox())?.height ?? 0))
      .toBeGreaterThan(0);
    return h;
  };
  const loading = await height();
  release();
  await expect(page.getByTestId('job-row-title').first()).toBeVisible({ timeout: 15_000 });
  const real = await height();
  expect(Math.abs(real - loading)).toBeLessThan(real * 0.2);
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
