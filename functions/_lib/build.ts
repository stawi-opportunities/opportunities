import { islandQuery, nearBucket } from '../../ui/app/src/components/listing/listingState';

// Edge-cache key helpers for server-rendered HTML.

/**
 * Build identity of a shell page, part of every edge-cache key for rendered
 * HTML: a hash of the whole shell, so any deploy that changes the app bundle
 * (hashed main-*.js), the stylesheet (main.css?v=<content hash>, see
 * head.html) or the template itself never reuses cached HTML.
 */
export function buildId(shellHtml: string): string {
  // FNV-1a, 32-bit: fast, dependency-free, plenty for a cache key.
  let h = 0x811c9dc5;
  for (let i = 0; i < shellHtml.length; i++) {
    h ^= shellHtml.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return (h >>> 0).toString(16).padStart(8, '0');
}

/**
 * The page's query string reduced to the params the list islands read, in a
 * fixed order (one definition with the island: listingState.islandQuery).
 */
export function islandSearch(url: URL): string {
  return islandQuery(url.search);
}
/**
 * A Link header that preloads the shell's stylesheet (the versioned
 * /css/main.css). Sent with server-rendered HTML so the browser, and
 * Cloudflare's Early Hints, start the one render-blocking request before
 * the body is parsed. '' when the shell has no stylesheet link.
 */
export function stylesheetPreload(shellHtml: string): string {
  const m = shellHtml.match(/<link\b[^>]*\brel="?stylesheet"?[^>]*\bhref="?([^"\s>]+)"?/);
  const href = m?.[1];
  return href && href.startsWith('/') ? `<${href}>; rel=preload; as=style` : '';
}

/** Query params that only track a visit: they never make a page a variant. */
const TRACKING = /^(utm_[a-z]+|fbclid|gclid|msclkid|ref)$/i;

/**
 * A filtered, searched or paginated copy of a list page (?q=, ?page=,
 * ?cursor=, ?kind=, any filter). Its rows are a subset or a reshuffle of the
 * clean URL, so it is served with noindex, follow: crawlers still follow its
 * links to listings, but only the clean URL (its canonical) is indexed.
 * `indexed` names params that select a distinct, canonical list instead
 * (a category's ?kind=), so they alone do not make a variant.
 */
export function isListVariant(url: URL, indexed: readonly string[] = []): boolean {
  for (const k of url.searchParams.keys()) {
    if (!TRACKING.test(k) && !indexed.includes(k)) return true;
  }
  return false;
}

/** True when the first list response (/api/search) has no results. */
export function isEmptyList(first: unknown): boolean {
  const results = (first as { results?: unknown } | null)?.results;
  return Array.isArray(results) && results.length === 0;
}

/**
 * The visitor's country from Cloudflare's CF-IPCountry, '' when it is unknown
 * (listingState.nearBucket).
 */
export function visitorNear(request: Request): string {
  return nearBucket(request.headers.get('cf-ipcountry'));
}

/**
 * Edge-cache key part for a rendered list page: the visitor bucket when the
 * page's first request is ordered by it (the default listing, params.near),
 * '' otherwise, so a filtered page stays one entry for every visitor.
 */
export function nearCacheKey(params: Record<string, string> | undefined): string {
  return params?.near ? `&__near=${encodeURIComponent(params.near)}` : '';
}

/** Any country, to ask a spec whether a page would be ordered by the visitor. */
export const NEAR_PROBE = 'KE';

/**
 * Edge-cache key part for a page ordered by the visitor (the default
 * listing): their country, or "-" for the plain newest-first order of a
 * visitor whose country is unknown. '' for a page whose order is the same for
 * everyone.
 *
 * Entries stay few: only a clean list URL (no search, filter or other sort)
 * is ordered by the visitor, nearBucket admits ISO country codes only, and
 * caches.default is per Cloudflare location, which serves a handful of
 * countries each. Every other URL keeps one entry for all visitors.
 */
export function visitorCacheKey(ordered: boolean, near: string): string {
  return ordered ? `&__near=${encodeURIComponent(near || '-')}` : '';
}

/**
 * The response for a page served from or into the edge cache. A page
 * ordered by the visitor's country (nearKey set, the generic bucket
 * included) goes out private: only
 * caches.default, keyed by the bucket, may share it. A URL-keyed shared
 * cache (a zone cache rule, which ignores Vary) would otherwise serve one
 * country's order to everyone, as apps/api/cmd/cache_headers.go notes for
 * the API. Every other page keeps its public headers.
 */
export function forVisitor(res: Response, nearKey: string): Response {
  if (!nearKey) return res;
  const out = new Response(res.body, res);
  out.headers.set('Cache-Control', VISITOR_CACHE);
  return out;
}

const VISITOR_CACHE = 'private, max-age=60, stale-while-revalidate=600';
