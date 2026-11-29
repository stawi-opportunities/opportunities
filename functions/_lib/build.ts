import { islandQuery } from '../../ui/app/src/components/listing/listingState';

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

/** Query params that only track a visit: they never make a page a variant. */
const TRACKING = /^(utm_[a-z]+|fbclid|gclid|msclkid|ref)$/i;

/**
 * A filtered, searched or paginated copy of a list page (?q=, ?page=,
 * ?cursor=, ?kind=, any filter). Its rows are a subset or a reshuffle of the
 * clean URL, so it is served with noindex, follow: crawlers still follow its
 * links to listings, but only the clean URL (its canonical) is indexed.
 */
export function isListVariant(url: URL): boolean {
  for (const k of url.searchParams.keys()) {
    if (!TRACKING.test(k)) return true;
  }
  return false;
}

/** True when the first list response (/api/search) has no results. */
export function isEmptyList(first: unknown): boolean {
  const results = (first as { results?: unknown } | null)?.results;
  return Array.isArray(results) && results.length === 0;
}
