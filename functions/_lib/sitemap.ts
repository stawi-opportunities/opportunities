// Listing sitemaps: an index at /sitemap.xml pointing at the Hugo-built page
// sitemap (/sitemap-pages.xml) and N listing chunks (/sitemaps/jobs/<n>.xml,
// every listing type, each URL under its own /<type>/ prefix).
// Chunks are built from GET /api/search (newest first, 50 per call), so a
// chunk costs CHUNK/PAGE subrequests; 1000 URLs = 20 calls stays well inside
// the Workers per-request subrequest limit.

import { apiGet, type Env } from './env';
import { escapeHtml } from './job-page';
import { opportunityHref } from '../../ui/app/src/utils/opportunityHref';

export const CHUNK = 1000;
const PAGE = 50;
const PARALLEL = 5;

interface SearchPage {
  total: number;
  results: { slug: string; kind?: string; posted_at?: string }[];
}

export async function jobTotal(env: Env): Promise<number> {
  const res = await apiGet(env, '/api/search?limit=1&sort=recent');
  if (!res.ok) throw new Error(`search total: HTTP ${res.status}`);
  const body = (await res.json()) as SearchPage;
  return Math.max(0, Number(body.total) || 0);
}

export function chunkCount(total: number): number {
  return Math.max(1, Math.ceil(total / CHUNK));
}

/** Slugs (with posted date) for chunk n (1-based). */
export async function chunkEntries(
  env: Env,
  n: number
): Promise<{ path: string; lastmod?: string }[]> {
  const start = (n - 1) * CHUNK;
  const offsets: number[] = [];
  for (let o = start; o < start + CHUNK; o += PAGE) offsets.push(o);
  const out: { path: string; lastmod?: string }[] = [];
  const seen = new Set<string>();
  for (let i = 0; i < offsets.length; i += PARALLEL) {
    const batch = offsets.slice(i, i + PARALLEL);
    const pages = await Promise.all(
      batch.map(async (o) => {
        const res = await apiGet(env, `/api/search?limit=${PAGE}&cursor=${o}&sort=recent`);
        if (!res.ok) throw new Error(`search page ${o}: HTTP ${res.status}`);
        return (await res.json()) as SearchPage;
      })
    );
    let done = false;
    for (const p of pages) {
      for (const r of p.results ?? []) {
        const path = opportunityHref(r.kind, r.slug);
        if (!path || seen.has(path)) continue;
        seen.add(path);
        const posted = r.posted_at && !Number.isNaN(Date.parse(r.posted_at)) ? r.posted_at.slice(0, 10) : undefined;
        out.push({ path, lastmod: posted });
      }
      if ((p.results ?? []).length < PAGE) done = true;
    }
    if (done) break;
  }
  return out;
}

export function urlsetXml(site: string, entries: { path: string; lastmod?: string }[]): string {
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
