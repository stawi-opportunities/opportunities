// Listing sitemaps: an index at /sitemap.xml pointing at the Hugo-built page
// sitemap (/sitemap-pages.xml) and N listing chunks (/sitemaps/jobs/<n>.xml,
// every listing type, each URL under its own /<type>/ prefix).
//
// Chunks walk GET /api/search (newest first) with the API's opaque keyset
// cursors; cursors are never parsed or computed. A chunk is a fixed number of
// API pages (5 x 50 = 250 URLs: pages are walked one after another and each
// costs ~2 s at the API today, so a chunk stays near 10 s); chunk n starts where chunk n-1 ended, so
// the start cursor of each chunk is kept in the edge cache once seen. A request walks at most BUDGET pages (Workers subrequest
// limit); a chunk whose start is not cached yet is reached from the nearest
// cached earlier start, and if that takes more than the budget the request
// answers 503 + Retry-After after caching the progress, so a crawler's retry
// continues from there. Keyset positions are stable as new listings arrive,
// unlike offsets.

import { apiGet, type Env } from './env';
import { escapeHtml, redistributionForbidden } from './job-page';
import { opportunityHref } from '../../ui/app/src/utils/opportunityHref';

const PAGE = 50;
/** API pages one request may fetch (the free plan allows 50 subrequests). */
const BUDGET = 40;
const START_TTL = 6 * 60 * 60;

/** API pages per chunk; SITEMAP_PAGES_PER_CHUNK lets tests use tiny chunks. */
export function pagesPerChunk(env: Env): number {
  const n = Number(env.SITEMAP_PAGES_PER_CHUNK);
  return Number.isInteger(n) && n > 0 ? n : 5;
}

interface SearchPage {
  total: number;
  has_more?: boolean;
  cursor_next?: string;
  limit?: number;
  results: {
    slug: string;
    kind?: string;
    posted_at?: string;
    apply_url?: string;
    redistribution_forbidden?: boolean;
  }[];
}

export class BudgetExceeded extends Error {}

/** Number of chunks: listings / page size actually served / pages per chunk. */
export async function chunkTotal(env: Env): Promise<number> {
  const res = await apiGet(env, `/api/search?sort=recent&limit=${PAGE}`);
  if (!res.ok) throw new Error(`search total: HTTP ${res.status}`);
  const body = (await res.json()) as SearchPage;
  const total = Math.max(0, Number(body.total) || 0);
  const perPage = Math.max(1, Number(body.limit) || PAGE); // the API may cap limit
  return Math.max(1, Math.ceil(Math.ceil(total / perPage) / pagesPerChunk(env)));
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

async function page(env: Env, cursor: string): Promise<SearchPage> {
  const q = new URLSearchParams({ sort: 'recent', limit: String(PAGE) });
  if (cursor) q.set('cursor', cursor);
  const res = await apiGet(env, `/api/search?${q}`);
  if (!res.ok) throw new Error(`search page: HTTP ${res.status}`);
  return (await res.json()) as SearchPage;
}

type Entry = { path: string; lastmod?: string };

/**
 * Entries of chunk n (1-based): API pages (n-1)*P .. n*P-1. `budget` counts
 * API pages; each chunk start crossed on the way is stored.
 */
export async function chunkEntries(
  env: Env,
  n: number,
  store: StartStore,
  budget = BUDGET
): Promise<Entry[]> {
  const per = pagesPerChunk(env);
  // Nearest known start at or before chunk n ('' starts chunk 1).
  let k = n;
  let cursor: string | undefined = n === 1 ? '' : await store.get(n);
  while (cursor === undefined && k > 1) {
    k--;
    cursor = k === 1 ? '' : await store.get(k);
  }
  let pageNo = (k - 1) * per; // index of the page `cursor` starts
  const first = (n - 1) * per;
  const out: Entry[] = [];
  const seen = new Set<string>();

  while (pageNo < first + per) {
    if (budget-- <= 0) throw new BudgetExceeded(`chunk ${n}: walk budget spent at page ${pageNo}`);
    const p = await page(env, cursor ?? '');
    if (pageNo >= first) {
      for (const r of p.results ?? []) {
        // A source whose terms forbid passing its listings on through feeds
        // (Himalayas) stays out of the sitemap; the page itself is served.
        if (redistributionForbidden(r)) continue;
        const path = opportunityHref(r.kind, r.slug);
        if (!path || seen.has(path)) continue;
        seen.add(path);
        const ok = r.posted_at && !Number.isNaN(Date.parse(r.posted_at));
        out.push({ path, lastmod: ok ? r.posted_at!.slice(0, 10) : undefined });
      }
    }
    const next = p.has_more ? (p.cursor_next ?? '') : '';
    if (!next) break;
    pageNo++;
    cursor = next;
    // Remember where each later chunk starts.
    if (pageNo % per === 0) await store.put(pageNo / per + 1, next);
  }
  return out;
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
