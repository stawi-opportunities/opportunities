// Search contract for the public pages, read the way a crawler reads them
// (raw HTTP, no JS): one H1, a title and description that fit in a result,
// the canonical on the site host, a share image, and the JSON-LD each page
// type promises (docs/marketing/positioning.md, section 9).
import { type APIRequestContext } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { expect, test } from '../support/test';

const FREE = JSON.parse(readFileSync(new URL('../../data/free_tier.json', import.meta.url), 'utf8')) as {
  visibleMatches: number;
  alertDelayHours: number;
  savedJobsLimit: number;
};

test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'HTTP only: once per run');

const SITE = 'https://stawicv.com';
const BRAND = ' · Stawi CV';

const decode = (s: string) =>
  s.replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;/g, "'");
const head = (html: string) => html.slice(0, html.indexOf('</head>'));
const title = (html: string) => decode(head(html).match(/<title>([^<]*)<\/title>/)?.[1] ?? '');
const meta = (html: string, key: string) =>
  decode(head(html).match(new RegExp(`<meta (?:name|property)="?${key}"? content="([^"]*)"`))?.[1] ?? '');
const canonical = (html: string) => head(html).match(/<link rel="?canonical"? href="?([^" >]+)"?/)?.[1];
const robots = (html: string) => meta(html, 'robots');

/** Every JSON-LD block on the page (head and body), by @type. */
function ldTypes(html: string): string[] {
  const out: string[] = [];
  for (const m of html.matchAll(/<script type="?application\/ld\+json"?>([\s\S]*?)<\/script>/g)) {
    out.push(String((JSON.parse(m[1]!) as { '@type': string })['@type']));
  }
  return out;
}

async function page(request: APIRequestContext, path: string) {
  const res = await request.get(path, { maxRedirects: 0 });
  expect(res.status(), path).toBe(200);
  return { res, html: await res.text() };
}

// Indexable pages and the JSON-LD each must carry.
const PAGES: Record<string, string[]> = {
  '/': ['WebSite', 'Organization'],
  '/jobs/': [],
  '/categories/': [],
  '/categories/healthcare/': ['BreadcrumbList'],
  '/scholarships/': ['BreadcrumbList'],
  '/tenders/': ['BreadcrumbList'],
  '/funding/': ['BreadcrumbList'],
  '/deals/': ['BreadcrumbList'],
  '/l/': [],
  '/l/ke/': ['BreadcrumbList'],
  '/l/ng/': ['BreadcrumbList'],
  '/pricing/': ['Product', 'BreadcrumbList'],
  '/faq/': ['FAQPage', 'BreadcrumbList'],
  '/about/': [],
  '/refunds/': [],
  '/guides/': ['BreadcrumbList'],
  '/guides/fake-job-scams/': ['Article', 'BreadcrumbList'],
  '/guides/ats-friendly-cv/': ['Article', 'BreadcrumbList'],
};

test.describe('public pages', () => {
  for (const [path, types] of Object.entries(PAGES)) {
    test(`${path}: one H1, short unique title, description, canonical, share image, JSON-LD`, async ({ request }) => {
      const { html } = await page(request, path);
      expect(html.match(/<h1[\s>]/g)?.length, 'exactly one h1').toBe(1);

      const t = title(html);
      expect(t.endsWith(BRAND), t).toBe(true);
      expect(t.length, t).toBeLessThanOrEqual(60);

      const d = meta(html, 'description');
      expect(d.length, d).toBeGreaterThan(50);
      expect(d.length, d).toBeLessThanOrEqual(155);
      expect(d).not.toContain('{brand}');

      expect(robots(html)).toBe('');
      expect(canonical(html)).toBe(`${SITE}${path}`);
      expect(meta(html, 'og:image')).toBe(`${SITE}/images/og-default.png`);
      expect(meta(html, 'twitter:card')).toBe('summary_large_image');
      // Content is English only: no hreflang alternates.
      expect(html).not.toContain('hreflang');

      const found = ldTypes(html);
      for (const type of types) expect(found, path).toContain(type);
      if (path !== '/') expect(found).not.toContain('WebSite');
    });
  }
});

test('every public page has its own title and description', async ({ request }) => {
  const titles = new Map<string, string>();
  const descriptions = new Map<string, string>();
  for (const path of Object.keys(PAGES)) {
    const { html } = await page(request, path);
    const t = title(html);
    const d = meta(html, 'description');
    expect(titles.get(t), `"${t}" on ${path} and ${titles.get(t)}`).toBeUndefined();
    expect(descriptions.get(d), `description on ${path} and ${descriptions.get(d)}`).toBeUndefined();
    titles.set(t, path);
    descriptions.set(d, path);
  }
});

test('FAQPage JSON-LD carries every question on the page, as plain text', async ({ request }) => {
  const { html } = await page(request, '/faq/');
  const shown = html.match(/<summary>/g)?.length ?? 0;
  const block = [...html.matchAll(/<script type="?application\/ld\+json"?>([\s\S]*?)<\/script>/g)]
    .map((m) => JSON.parse(m[1]!) as { '@type': string; mainEntity?: { name: string; acceptedAnswer: { text: string } }[] })
    .find((b) => b['@type'] === 'FAQPage')!;
  expect(block.mainEntity!.length).toBe(shown);
  for (const q of block.mainEntity!) {
    expect(q.name).not.toContain('{brand}');
    expect(q.acceptedAnswer.text).not.toMatch(/<[a-z]|\{[a-zA-Z]+\}/);
  }
  // Free-plan limits come from data/free_tier.json, not hard-coded copy.
  const free = block.mainEntity!.find((q) => /free plan/i.test(q.name))!.acceptedAnswer.text;
  expect(free).toContain(`${FREE.alertDelayHours / 24} days`);
  expect(free).toContain(`${FREE.alertDelayHours} hours`);
  expect(free).toContain(`up to ${FREE.savedJobsLimit} jobs`);
});

test('pricing offers match the prices shown', async ({ request }) => {
  const { html } = await page(request, '/pricing/');
  const offers = [...html.matchAll(/<script type="?application\/ld\+json"?>([\s\S]*?)<\/script>/g)]
    .map((m) => JSON.parse(m[1]!) as { '@type': string; name?: string; sku?: string; offers?: { price: string; priceCurrency: string } })
    .filter((b) => b['@type'] === 'Product');
  // Starter is the only plan on sale (billing.OfferedPlans), plus the one-off
  // report and one job post of each length sold (billing.PostingProducts()).
  expect(offers.map((o) => [o.sku, o.offers!.price, o.offers!.priceCurrency])).toEqual([
    ['starter', '10.00', 'USD'],
    ['ats_report', '2.00', 'USD'],
    ['post_14d', '8.00', 'USD'],
    ['post_30d', '12.00', 'USD'],
    ['post_60d', '24.00', 'USD'],
    ['post_90d', '36.00', 'USD'],
  ]);
  expect(offers.map((o) => o.name)).toEqual([
    'Stawi CV Starter plan',
    'Stawi CV ATS report',
    'Stawi CV job post, 14 days',
    'Stawi CV job post, 1 month',
    'Stawi CV job post, 2 months',
    'Stawi CV job post, 3 months',
  ]);
  expect(html).toMatch(/data-plan="?starter"?[\s\S]*?US\$10</);
  // Each post offer is the one-post price shown in its row of the posting table.
  for (const [days, shown] of [['14', 'US$8'], ['30', 'US$12'], ['60', 'US$24'], ['90', 'US$36']]) {
    const row = html.match(new RegExp(`<tr[^>]*data-days="?${days}"?[^>]*>([\\s\\S]*?)</tr>`))?.[1] ?? '';
    expect(row.match(/<td[^>]*>([^<]*)<\/td>/)?.[1], `${days}-day post`).toBe(shown);
  }
  expect(html).not.toMatch(/managed|dedicated agent/i);
});

test('search, filtered and paged lists are noindex, follow; tracking params are not', async ({ request }) => {
  const robotsHeader = async (path: string) => (await request.get(path)).headers()['x-robots-tag'] ?? '';
  expect(await robotsHeader('/jobs/')).toBe('');
  expect(await robotsHeader('/jobs/?utm_source=whatsapp&fbclid=x')).toBe('');
  for (const path of ['/jobs/?q=nurse', '/jobs/?page=2', '/l/ke/?cursor=abc', '/tenders/?kind=deal']) {
    expect(await robotsHeader(path), path).toBe('noindex, follow');
  }
  const { html } = await page(request, '/search/');
  expect(robots(html)).toBe('noindex, follow');
});

test('app, auth and template pages stay out of the index', async ({ request }) => {
  for (const path of ['/dashboard/', '/login/', '/onboarding/', '/job/', '/category/']) {
    const { html } = await page(request, path);
    expect(robots(html), path).toContain('noindex');
    expect(canonical(html), path).toBeUndefined();
  }
  const res = await request.get('/no-such-page/');
  expect(res.status()).toBe(404);
  expect(robots(await res.text())).toBe('noindex');
});

test('the page sitemap lists indexable pages only', async ({ request }) => {
  const xml = await (await request.get('/sitemap-pages.xml')).text();
  const locs = [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]!);
  expect(locs.every((u) => u.startsWith(`${SITE}/`))).toBe(true);
  for (const path of Object.keys(PAGES)) expect(locs, path).toContain(`${SITE}${path}`);
  for (const path of ['/search/', '/dashboard/', '/login/', '/onboarding/', '/job/', '/category/']) {
    expect(locs, path).not.toContain(`${SITE}${path}`);
  }
  const robotsTxt = await (await request.get('/robots.txt')).text();
  expect(robotsTxt).toContain(`Sitemap: ${SITE}/sitemap.xml`);
});
