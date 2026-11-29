// Edge-cache key helpers for server-rendered HTML.

/** Build identity of a shell page: its hashed app entry (changes every deploy
 *  that changes the app). Part of every edge-cache key for rendered HTML. */
export function buildId(shellHtml: string): string {
  return shellHtml.match(/\/app\/assets\/main-[A-Za-z0-9_-]+\.js/)?.[0] ?? 'none';
}

/** Query params the list islands read (JobList: cursor/page; CategoryPage: kind). */
export const ISLAND_PARAMS = ['cursor', 'page', 'kind'] as const;

/** The page's query string reduced to ISLAND_PARAMS, in a fixed order. */
export function islandSearch(url: URL): string {
  const kept = new URLSearchParams();
  for (const k of ISLAND_PARAMS) {
    const v = url.searchParams.get(k);
    if (v) kept.set(k, v);
  }
  const q = kept.toString();
  return q ? `?${q}` : '';
}

