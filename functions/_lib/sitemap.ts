// Listing sitemaps: an index at /sitemap.xml pointing at the Hugo-built page
// sitemap (/sitemap-pages.xml) and N listing chunks (/sitemaps/jobs/<n>.xml,
// every listing type, each URL under its own /<type>/ prefix).
//
// Chunks come from the API's bulk sitemap feed:
// GET /api/sitemap/opportunities?limit=&cursor= returns every live listing of
// every kind as {slug, kind, lastmod} in keyset pages ordered by canonical id
// (an xid, so roughly by first sighting). The feed already leaves out
// listings whose source forbids redistribution (redistributablePred in
// apps/api/cmd/sitemap.go), so no filter runs here. One feed page is one
// chunk. The cursor is opaque; chunk n starts at the cursor_next that ended
// chunk n-1, kept in the edge cache once seen. A chunk whose start is not
// cached yet is reached from the nearest cached earlier start (one call per
// chunk skipped); past the walk budget the request answers 503 + Retry-After
// with its progress cached.
//
// Chunk contents are only roughly stable: new listings append to the last
// chunk, but a listing that closes leaves its chunk one shorter, and once the
// cached starts expire (START_TTL) the boundaries are re-walked and every later
// listing moves forward by the number removed. That is far less churn than
// the newest-first search walk, where every arrival shifted every chunk.

import { apiGet, type Env } from './env';
import { escapeHtml } from './job-page';
import { opportunityHref } from '../../ui/app/src/utils/opportunityHref';

/** Feed calls one request may make (the free plan allows 50 subrequests). */
const BUDGET = 40;
const START_TTL = 6 * 60 * 60;
/** The feed's page cap when the API does not report one (apps/api/cmd/sitemap.go). */
const FEED_MAX = 10000;
const FEED = '/api/sitemap/opportunities';

/** URLs per chunk asked of the feed; SITEMAP_FEED_LIMIT lets tests use tiny pages. */
export function feedLimit(env: Env): number {
  const n = Number(env.SITEMAP_FEED_LIMIT);
  return Number.isInteger(n) && n > 0 ? n : 5000;
}

interface FeedPage {
  items: { slug: string; kind?: string; lastmod?: string }[];
  /** Only on the first page. */
  total?: number;
  has_more?: boolean;
  cursor_next?: string;
  /** Page size the API applied, and the most it serves per page. */
  limit?: number;
  max_limit?: number;
}

export class BudgetExceeded extends Error {}
/** The feed answered, but with nothing usable (no total, or no listings). */
export class EmptyFeed extends Error {}

/**
 * Number of chunks, from the total the feed reports on its first page and
 * the page size it will actually serve (it caps limit at max_limit). Throws
 * EmptyFeed when the feed reports no listings: a live site always has some,
 * so that answer is not trusted enough to cache an index on.
 */
export async function chunkTotal(env: Env): Promise<number> {
  const res = await apiGet(env, `${FEED}?limit=1`);
  if (!res.ok) throw new Error(`sitemap feed total: HTTP ${res.status}`);
  const body = (await res.json()) as FeedPage;
  const total = Number(body.total);
  if (!Number.isFinite(total)) throw new EmptyFeed('sitemap feed total: missing');
  if (total <= 0) throw new EmptyFeed('sitemap feed total: 0');
  const cap = Number(body.max_limit) > 0 ? Number(body.max_limit) : FEED_MAX;
  return Math.ceil(total / Math.min(feedLimit(env), cap));
}

/** Small state store on the edge cache: chunk start cursors. */
export interface StartStore {
  get(n: number): Promise<string | undefined>;
  put(n: number, cursor: string): Promise<void>;
}

export function cacheStartStore(origin: string, ns = ''): StartStore {
  const cache = (caches as unknown as { default: Cache }).default;
  const key = (n: number) => new Request(`${origin}/__sitemap-state/start/${n}?${ns}`);
  return {
    async get(n) {
      const hit = await cache.match(key(n));
      return hit ? await hit.text() : undefined;
    },
    async put(n, cursor) {
      await cache.put(
        key(n),
        new Response(cursor, { headers: { 'Cache-Control': `public, max-age=${START_TTL}` } })
      );
    },
  };
}

async function page(env: Env, cursor: string): Promise<string> {
  const q = new URLSearchParams({ limit: String(feedLimit(env)) });
  if (cursor) q.set('cursor', cursor);
  const res = await apiGet(env, `${FEED}?${q}`, 15_000);
  if (!res.ok) throw new Error(`sitemap feed page: HTTP ${res.status}`);
  return await res.text();
}

/**
 * has_more and cursor_next of a feed page, without parsing its items. A
 * chunk walk crosses whole pages it does not serve; parsing 5000 items costs
 * ~5 ms of CPU each, which a Workers free-plan request (10 ms) cannot afford
 * for even two. The API writes the items first and these fields after them;
 * the key "has_more" cannot occur unescaped inside a string value, so its
 * last occurrence is the key. Falls back to a full parse.
 */
export function pageLinks(text: string): Pick<FeedPage, 'has_more' | 'cursor_next'> {
  const at = text.lastIndexOf('"has_more"');
  if (at > 0) {
    try {
      return JSON.parse(`{${text.slice(at)}`) as FeedPage;
    } catch {
      // not the API's field order: parse it all
    }
  }
  return JSON.parse(text) as FeedPage;
}

type Entry = { path: string; lastmod?: string };

/**
 * Entries of chunk n (1-based): feed page n, or null when the feed ends
 * before chunk n. Chunk starts crossed on the way are stored. A page may be
 * shorter than the limit while has_more is set; the next chunk still starts
 * at its cursor_next, so nothing is skipped or repeated.
 */
export async function chunkEntries(
  env: Env,
  n: number,
  store: StartStore,
  budget = BUDGET
): Promise<Entry[] | null> {
  // Nearest known start at or before chunk n ('' starts chunk 1).
  let k = n;
  let cursor: string | undefined = n === 1 ? '' : await store.get(n);
  while (cursor === undefined && k > 1) {
    k--;
    cursor = k === 1 ? '' : await store.get(k);
  }
  for (;;) {
    if (budget-- <= 0) throw new BudgetExceeded(`chunk ${n}: walk budget spent at chunk ${k}`);
    const text = await page(env, cursor ?? '');
    const full = k === n ? (JSON.parse(text) as FeedPage) : undefined;
    const p = full ?? pageLinks(text);
    const next = p.has_more ? (p.cursor_next ?? '') : '';
    if (next) await store.put(k + 1, next);
    if (full) {
      const out: Entry[] = [];
      const seen = new Set<string>();
      for (const it of full.items ?? []) {
        const path = opportunityHref(it.kind, it.slug);
        if (!path || seen.has(path)) continue;
        seen.add(path);
        const lastmod = it.lastmod && /^\d{4}-\d{2}-\d{2}/.test(it.lastmod) ? it.lastmod.slice(0, 10) : undefined;
        out.push({ path, lastmod });
      }
      return out;
    }
    if (!next) return null; // the feed ended before chunk n
    k++;
    cursor = next;
  }
}

export function urlsetXml(site: string, entries: Entry[]): string {
  const rows = entries
    .map(
      (e) =>
        `<url><loc>${escapeHtml(`${site}${e.path}`)}</loc>${
          e.lastmod ? `<lastmod>${e.lastmod}</lastmod>` : ''
        }</url>`
    )
    .join('\n');
  return `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${rows}\n</urlset>\n`;
}

export function indexXml(site: string, chunks: number, lastmod: string): string {
  const maps = [`${site}/sitemap-pages.xml`];
  for (let i = 1; i <= chunks; i++) maps.push(`${site}/sitemaps/jobs/${i}.xml`);
  const rows = maps
    .map((loc) => `<sitemap><loc>${escapeHtml(loc)}</loc><lastmod>${lastmod}</lastmod></sitemap>`)
    .join('\n');
  return `<?xml version="1.0" encoding="UTF-8"?>\n<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${rows}\n</sitemapindex>\n`;
}

export const XML_HEADERS = {
  'Content-Type': 'application/xml; charset=utf-8',
  'Cache-Control': 'public, max-age=3600, s-maxage=3600',
};
