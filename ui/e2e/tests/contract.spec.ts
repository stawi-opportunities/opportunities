// No-JS contract tests: raw HTTP, the way a crawler sees the site. Runs
// against the local build (wrangler pages dev + fixture API) by default, or a
// deployed site with BASE_URL=https://... (CONTRACT_LIVE=1 skips the cases
// that need fixture-only slugs). Listing URLs are discovered from the
// sitemap, so the same checks work on real data.
import { request as httpRequest } from 'node:http';
import { request as httpsRequest } from 'node:https';
import { type APIRequestContext } from '@playwright/test';
import { expect, test } from '../support/test';
// @ts-ignore -- plain ESM fixture module
import { BOOM_SLUG, DUPLICATE_SLUG, EXPIRED_SLUG, GONE_SLUG, JOBS, MALFORMED_SLUG, MISSING_SLUG, NOW, OTHER_KINDS, SCHOLARSHIP_SLUG, XSS_SLUG } from '../fixtures/data.mjs';

const LIVE = !!process.env.CONTRACT_LIVE;
const SITE = 'https://stawicv.com';
const EMPLOYMENT = new Set(['FULL_TIME', 'PART_TIME', 'CONTRACTOR', 'TEMPORARY', 'INTERN', 'VOLUNTEER', 'PER_DIEM', 'OTHER']);

test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'HTTP only: once per run');
// The deployed site answers over the internet, and a sitemap test fetches
// every page it lists: the local 30 s budget is too short there.
if (LIVE) test.describe.configure({ timeout: 300_000 });

const head = (html: string) => html.slice(0, html.indexOf('</head>'));
const attr = (html: string, re: RegExp) => html.match(re)?.[1];
const metaContent = (html: string, key: string) =>
  attr(head(html), new RegExp(`<meta (?:name|property)="?${key}"? content="([^"]*)"`));
const canonicalOf = (html: string) => attr(head(html), /<link rel="?canonical"? href="?([^" >]+)"?/);
const decode = (s: string) =>
  s.replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"').replace(/&#39;/g, "'");

function ldBlocks(html: string): Record<string, unknown>[] {
  const out: Record<string, unknown>[] = [];
  for (const m of head(html).matchAll(/<script type="?application\/ld\+json"?>([\s\S]*?)<\/script>/g)) {
    out.push(JSON.parse(m[1]!)); // throws (fails the test) on invalid JSON
  }
  return out;
}

async function get(request: APIRequestContext, url: string) {
  const res = await request.get(url, { maxRedirects: 0 });
  return { res, html: await res.text() };
}

async function sitemapUrls(request: APIRequestContext): Promise<{ index: string; pages: string[]; listings: string[] }> {
  const { res, html: index } = await get(request, '/sitemap.xml');
  expect(res.status()).toBe(200);
  expect(res.headers()['content-type']).toContain('xml');
  const maps = [...index.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]!);
  const local = (u: string) => new URL(u).pathname;
  const pagesXml = await (await request.get(local(maps.find((m) => m.endsWith('/sitemap-pages.xml'))!))).text();
  const chunk = maps.find((m) => /\/sitemaps\/jobs\/1\.xml$/.test(m))!;
  const chunkXml = await (await request.get(local(chunk))).text();
  return {
    index,
    pages: [...pagesXml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]!),
    listings: [...chunkXml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => decode(m[1]!)),
  };
}

test.describe('sitemaps', () => {
  test('index lists the page sitemap and listing chunks; no private or redirect URLs', async ({ request }) => {
    const { index, pages, listings } = await sitemapUrls(request);
    expect(index).toContain('<sitemapindex');
    expect(index).toContain(`${SITE}/sitemap-pages.xml`);
    expect(index).toMatch(new RegExp(`${SITE}/sitemaps/jobs/1\\.xml`));
    expect(listings.length).toBeGreaterThan(0);
    expect(listings.every((u) => /^https:\/\/stawicv\.com\/(jobs|scholarships|tenders|deals|funding)\/[^/]+\/$/.test(u))).toBe(true);
    const bad = pages.filter((u) => /\/(auth|dashboard|onboarding|admin|login|job|scholarship|tender|deal|funding-detail|tags|category)\//.test(new URL(u).pathname));
    expect(bad).toEqual([]);
  });

  test('every page-sitemap URL and a sample of listings answer 200 with a self-canonical', async ({ request }) => {
    const { pages, listings } = await sitemapUrls(request);
    const sample = [...pages, ...listings.slice(0, 4)];
    // A few at a time: one by one, a live site's page list outlasts any
    // sensible budget.
    for (let i = 0; i < sample.length; i += 8) {
      await Promise.all(
        sample.slice(i, i + 8).map(async (u) => {
          const { res, html } = await get(request, new URL(u).pathname);
          expect(res.status(), u).toBe(200);
          expect(canonicalOf(html), u).toBe(u);
        })
      );
    }
  });

  test('chunks past the end are 404', async ({ request }) => {
    expect((await request.get('/sitemaps/jobs/999.xml', { maxRedirects: 0 })).status()).toBe(404);
    expect((await request.get('/sitemaps/jobs/0.xml', { maxRedirects: 0 })).status()).toBe(404);
  });
});

/** The fields of the listing a job page embeds for the client that decide its JobPosting. */
type Snapshot = {
  title?: string;
  issuing_entity?: string;
  posted_at?: string;
  apply_url?: string;
  redistribution_forbidden?: boolean;
  anchor_location?: { country?: string; region?: string; city?: string };
  attributes?: Record<string, unknown>;
};

/** The listing a job page embeds for the client (the API record, sanitised). */
function snapshotOf(html: string): Snapshot | null {
  const m = html.match(/<script type="?application\/json"? id="?opportunity-snapshot"?>([\s\S]*?)<\/script>/);
  return m ? (JSON.parse(m[1]!) as Snapshot) : null;
}

/**
 * Whether Google's JobPosting rules let this listing carry one: a posting
 * date, a title, a hiring organisation and a place, from a source whose terms
 * allow it (functions/_lib/job-page.ts redistributionForbidden), and not a
 * household's free post (no organisation to name). On real data some
 * listings lack a posting date, so the JobPosting checks run on listings
 * that qualify; a qualifying listing without one still fails. (Playwright
 * cannot load the Functions' modules, so the rule is restated here.)
 */
function qualifiesForJobPosting(snap: Snapshot): boolean {
  let host = '';
  try {
    host = snap.apply_url ? new URL(snap.apply_url).hostname.toLowerCase().replace(/\.$/, '') : '';
  } catch {
    host = '';
  }
  const forbidden =
    snap.redistribution_forbidden === true ||
    snap.attributes?.source_terms === 'no_redistribution' ||
    host === 'himalayas.app' ||
    host.endsWith('.himalayas.app');
  const household = snap.attributes?.apply_channel === 'stawi_post' && snap.attributes?.poster === 'household';
  const loc = snap.anchor_location ?? {};
  return (
    !!snap.posted_at &&
    !Number.isNaN(Date.parse(snap.posted_at)) &&
    !!snap.title?.trim() &&
    !!snap.issuing_entity?.trim() &&
    !!(loc.country?.trim() || loc.region?.trim() || loc.city?.trim()) &&
    !forbidden &&
    !household
  );
}

/** The first `want` job pages (in sitemap order) whose listing qualifies for a JobPosting. */
async function jobPostingPages(request: APIRequestContext, urls: string[], want: number) {
  const out: { url: string; res: Awaited<ReturnType<typeof get>>['res']; html: string }[] = [];
  for (const url of urls.slice(0, 60)) {
    const { res, html } = await get(request, new URL(url).pathname);
    const snap = res.status() === 200 ? snapshotOf(html) : null;
    if (snap && qualifiesForJobPosting(snap)) out.push({ url, res, html });
    if (out.length === want) break;
  }
  return out;
}

/** GET with the path sent byte for byte (like curl --path-as-is): no client-side dot-segment normalisation. */
function rawGet(base: string, path: string): Promise<{ status: number; body: string; headers: Record<string, string | string[] | undefined> }> {
  const u = new URL(base);
  const req = u.protocol === 'https:' ? httpsRequest : httpRequest;
  return new Promise((resolve, reject) => {
    const r = req({ host: u.hostname, port: u.port || undefined, path, method: 'GET', headers: { host: u.host } }, (res) => {
      const chunks: Buffer[] = [];
      res.on('data', (c: Buffer) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks).toString(), headers: res.headers }));
    });
    r.on('error', reject);
    r.end();
  });
}

test.describe('dot segments sent raw', () => {
  test('/jobs/%2e/ is the jobs list (not the detail shell); %2e%2e is never an indexable listing', async ({ baseURL }) => {
    for (const [path, canonical] of [
      ['/jobs/%2e/', `${SITE}/jobs/`],
      ['/jobs/%2E/', `${SITE}/jobs/`],
      ['/scholarships/%2e/', `${SITE}/scholarships/`],
    ] as const) {
      const res = await rawGet(baseURL!, path);
      expect(res.status, path).toBe(200);
      expect(canonicalOf(res.body), path).toBe(canonical);
      expect(res.body, path).not.toMatch(/id="?mount-(job|scholarship)-detail"?/);
    }
    for (const path of ['/jobs/%2e%2e/', '/jobs/%2e%2e/x/']) {
      const res = await rawGet(baseURL!, path);
      const indexableShell =
        /id="?mount-[a-z-]+-detail"?/.test(res.body) && !/<meta name="?robots"? content="?noindex/.test(head(res.body));
      expect(indexableShell, path).toBe(false);
    }
  });
});

test.describe('job pages without JavaScript', () => {
  test('head tags, JobPosting JSON-LD and the article are server-rendered', async ({ request }) => {
    const { listings } = await sitemapUrls(request);
    const jobUrls = listings.filter((u) => u.includes('/jobs/'));
    const jobs = await jobPostingPages(request, jobUrls, 3);
    // The fixture's jobs all qualify: locally, never fewer pages than before.
    if (LIVE) expect(jobs.length).toBeGreaterThan(0);
    else expect(jobs).toHaveLength(Math.min(3, jobUrls.length));
    for (const { url, res, html } of jobs) {
      expect(res.status(), url).toBe(200);
      expect(res.headers()['content-type']).toContain('text/html');
      expect(res.headers()['cache-control']).toMatch(/max-age=\d+/);

      const h1 = decode(html.match(/<h1[^>]*>([\s\S]*?)<\/h1>/)?.[1] ?? '');
      expect(h1.length, url).toBeGreaterThan(0);
      const title = decode(head(html).match(/<title>([^<]*)<\/title>/)?.[1] ?? '');
      expect(title).toContain(h1);
      expect(head(html).match(/<title>/g)).toHaveLength(1);
      expect(canonicalOf(html)).toBe(url);
      expect(metaContent(html, 'og:url')).toBe(url);
      expect(decode(metaContent(html, 'og:title') ?? '')).toContain(h1);
      const desc = decode(metaContent(html, 'description') ?? '');
      expect(desc.length).toBeGreaterThan(20);
      expect(desc.length).toBeLessThanOrEqual(160);
      expect(metaContent(html, 'twitter:card')).toBeTruthy();
      expect(head(html)).not.toMatch(/<meta name="?robots"? content="?noindex/);

      const postings = ldBlocks(html).filter((b) => b['@type'] === 'JobPosting');
      expect(postings, url).toHaveLength(1);
      const p = postings[0]!;
      expect(p['@context']).toBe('https://schema.org');
      expect(p.title).toBe(h1);
      expect(String(p.description).length).toBeGreaterThan(10);
      expect(Date.parse(String(p.datePosted))).not.toBeNaN();
      expect((p.hiringOrganization as { name?: string }).name).toBeTruthy();
      expect(p.url).toBe(url);
      expect(p.directApply).toBe(false);
      expect(p.jobLocation || p.jobLocationType).toBeTruthy();
      if (p.employmentType) expect(EMPLOYMENT.has(String(p.employmentType))).toBe(true);
      // The local server renders at the fixtures' time (E2E_NOW); a deployed site at the real time.
      if (p.validThrough) expect(Date.parse(String(p.validThrough))).toBeGreaterThan(LIVE ? Date.now() : NOW);
      const target = ((p.potentialAction as { target?: { url?: string } })?.target ?? {}).url;
      if (target) expect(target).toMatch(/^https?:\/\//);
      expect(ldBlocks(html).some((b) => b['@type'] === 'BreadcrumbList')).toBe(true);

      // The description itself is in the HTML, inside the article.
      expect(html).toMatch(/<section class="prose[^"]*"[^>]*aria-label="?Job description"?>\s*<\w/);
    }
  });

  test('an unknown slug is a real 404 with noindex', async ({ request }) => {
    const { res, html } = await get(request, `/jobs/${MISSING_SLUG}/`);
    expect(res.status()).toBe(404);
    expect(res.headers()['x-robots-tag']).toContain('noindex');
    expect(head(html)).toMatch(/<meta name="?robots"? content="?noindex/);
    expect(ldBlocks(html).some((b) => b['@type'] === 'JobPosting')).toBe(false);
  });

  test('a path without the trailing slash redirects to the canonical URL', async ({ request }) => {
    const res = await request.get(`/jobs/${MISSING_SLUG}`, { maxRedirects: 0 });
    expect([301, 308]).toContain(res.status());
    expect(res.headers()['location']).toMatch(new RegExp(`/jobs/${MISSING_SLUG}/$`));
  });
});

test.describe('fixture-only status cases', () => {
  test.skip(LIVE, 'needs fixture slugs');

  test('listing chunks (one API page each here) cover every listing exactly once', async ({ request }) => {
    const index = await (await request.get('/sitemap.xml')).text();
    const chunks = [...index.matchAll(/<loc>[^<]*(\/sitemaps\/jobs\/\d+\.xml)<\/loc>/g)].map((m) => m[1]!);
    expect(chunks.length).toBeGreaterThan(1);
    const urls: string[] = [];
    for (const c of chunks) {
      const res = await request.get(c);
      expect(res.status(), c).toBe(200);
      urls.push(...[...(await res.text()).matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]!));
    }
    const all = [...JOBS, ...OTHER_KINDS];
    expect(urls).toHaveLength(all.length);
    expect(new Set(urls).size).toBe(all.length);
  });

  test('an expired listing is 410 with noindex, still shows the closed job, no JobPosting', async ({ request }) => {
    const { res, html } = await get(request, `/jobs/${EXPIRED_SLUG}/`);
    expect(res.status()).toBe(410);
    expect(res.headers()['x-robots-tag']).toContain('noindex');
    expect(head(html)).toMatch(/<meta name="?robots"? content="?noindex/);
    expect(html).toContain('This job is no longer accepting applications.');
    expect(ldBlocks(html).some((b) => b['@type'] === 'JobPosting')).toBe(false);
  });

  test('an API 410 passes through as 410 with noindex', async ({ request }) => {
    const { res, html } = await get(request, `/jobs/${GONE_SLUG}/`);
    expect(res.status()).toBe(410);
    expect(head(html)).toMatch(/<meta name="?robots"? content="?noindex/);
  });

  test('an API outage is 503 with Retry-After and the client shell (not a 404)', async ({ request }) => {
    const { res, html } = await get(request, `/jobs/${BOOM_SLUG}/`);
    expect(res.status()).toBe(503);
    expect(res.headers()['retry-after']).toBeTruthy();
    expect(res.headers()['cache-control']).toContain('no-store');
    expect(html).toMatch(/id="?mount-job-detail"?/);
  });

  test('a malformed API record is 503 with the client shell, never a 500', async ({ request }) => {
    test.skip(LIVE, 'fixture record');
    const { res, html } = await get(request, `/jobs/${MALFORMED_SLUG}/`);
    expect(res.status()).toBe(503);
    expect(html).toMatch(/id="?mount-job-detail"?/);
  });

  test('canonical id and wrong type prefix 301 to the one canonical URL', async ({ request }) => {
    const job = JOBS[0];
    let res = await request.get(`/jobs/canon-${job.slug.slice(-8)}/`, { maxRedirects: 0 });
    expect(res.status()).toBe(301);
    expect(res.headers()['location']).toBe(`/jobs/${job.slug}/`);
    res = await request.get(`/jobs/${SCHOLARSHIP_SLUG}/`, { maxRedirects: 0 });
    expect(res.status()).toBe(301);
    expect(res.headers()['location']).toBe(`/scholarships/${SCHOLARSHIP_SLUG}/`);
  });

  test('a merged duplicate 301s to the listing that survived', async ({ request }) => {
    const res = await request.get(`/jobs/${DUPLICATE_SLUG}/`, { maxRedirects: 0 });
    expect(res.status()).toBe(301);
    expect(res.headers()['location']).toBe(`/jobs/${JOBS[0].slug}/`);
  });

  test('other listing types are server-rendered too (no JobPosting)', async ({ request }) => {
    const { res, html } = await get(request, `/scholarships/${SCHOLARSHIP_SLUG}/`);
    expect(res.status()).toBe(200);
    expect(canonicalOf(html)).toBe(`${SITE}/scholarships/${SCHOLARSHIP_SLUG}/`);
    expect(html).toMatch(/<h1[^>]*>DAAD Masters Scholarship 2027<\/h1>/);
    // WebSite and Organization are on the home page only.
    expect(ldBlocks(html).map((b) => b['@type'])).toEqual(['BreadcrumbList']);
  });

  test('scraped XSS in the description or title never reaches the page as markup', async ({ request }) => {
    const { res, html } = await get(request, `/jobs/${XSS_SLUG}/`);
    expect(res.status()).toBe(200);
    const article = html.slice(html.indexOf('data-ssr="job"'), html.indexOf('</article>'));
    expect(article).toContain('Real text &amp; more.');
    expect(article).not.toMatch(/<script|<img|onerror|javascript:|<xmp|<noscript/i);
    // Title is escaped in <title>, h1 and JSON-LD; the JSON-LD cannot close its script.
    expect(head(html)).not.toMatch(/<\/title><script>alert/);
    expect(html.match(/<\/script>/g)?.length).toBe(html.match(/<script/g)?.length);
    const posting = ldBlocks(html).find((b) => b['@type'] === 'JobPosting')!;
    expect(String(posting.title)).toBe('Evil </title><script>alert(6)</script> Role');
    expect(String(posting.description)).not.toMatch(/<script|onerror|javascript:/i);
    const embedded = html.match(/<script type="?application\/json"? id="?opportunity-snapshot"?>([\s\S]*?)<\/script>/)![1]!;
    expect(JSON.parse(embedded).description).not.toMatch(/<script|onerror|javascript:/i);
  });

  test('a non-http apply link gets no apply button', async ({ request }) => {
    const { html } = await get(request, `/jobs/${XSS_SLUG}/`);
    const body = html.slice(html.indexOf('data-ssr="job"'));
    expect(body).not.toMatch(/data-testid="?apply-button"?/);
    expect(body).toMatch(/Browse open jobs/);
  });
});
