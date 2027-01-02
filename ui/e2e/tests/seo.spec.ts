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
  '/pricing/employers/': ['Product', 'BreadcrumbList'],
  '/faq/': ['FAQPage', 'BreadcrumbList'],
  '/about/': [],
  '/stories/': [],
  '/fairness/': [],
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
      // Every {placeholder} in the copy is filled, in the body too.
      expect(html).not.toMatch(/\{(?:brand|starter|managed|atsReport)\}/);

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

type Offer = { '@type': string; name?: string; sku?: string; offers?: { price: string; priceCurrency: string } };
const productsOf = (html: string) =>
  [...html.matchAll(/<script type="?application\/ld\+json"?>([\s\S]*?)<\/script>/g)]
    .map((m) => JSON.parse(m[1]!) as Offer)
    .filter((b) => b['@type'] === 'Product')
    .map((o) => [o.name, o.sku, o.offers!.price, o.offers!.priceCurrency]);
/** The plan cards on a page, with the price each shows. */
const cardsOf = (html: string) =>
  [...html.matchAll(/<article[^>]*data-plan="?([a-z0-9_]+)"?[\s\S]*?data-role="?amount"?[^>]*>([^<]*)</g)].map((m) => [m[1], m[2]]);

// Never more than two things to buy on a page: job seekers see the two
// subscriptions, employers the two post lengths, and each page's structured
// data names exactly what its cards show.
test('pricing offers match the prices shown, two to a page', async ({ request }) => {
  const seekers = (await page(request, '/pricing/')).html;
  expect(cardsOf(seekers)).toEqual([
    ['starter', 'US$11'],
    ['managed', 'US$97'],
  ]);
  expect(productsOf(seekers)).toEqual([
    ['Stawi CV Starter plan', 'starter', '11.00', 'USD'],
    ['Stawi CV Managed plan', 'managed', '97.00', 'USD'],
  ]);
  const employers = (await page(request, '/pricing/employers/')).html;
  expect(cardsOf(employers)).toEqual([
    ['post_14d', 'US$7'],
    ['post_30d', 'US$13'],
  ]);
  expect(productsOf(employers)).toEqual([
    ['Stawi CV job post, 14 days', 'post_14d', '7.00', 'USD'],
    ['Stawi CV job post, 1 month', 'post_30d', '13.00', 'USD'],
  ]);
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
