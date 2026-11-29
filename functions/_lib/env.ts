export interface Env {
  /** Static assets of the Pages project (the Hugo build). */
  ASSETS: Fetcher;
  /** Discovery API base, default https://api.stawi.org/opportunities. */
  JOBS_API_URL?: string;
  /** Canonical site origin, default https://opportunities.stawi.org. */
  SITE_URL?: string;
  /**
   * Tests only: name of a request header whose value is added to every
   * edge-cache key, so parallel tests never share cached pages. Unset in
   * production.
   */
  E2E_CACHE_NS_HEADER?: string;
  /** Tests only: sitemap feed page size = URLs per chunk (default 5000). */
  SITEMAP_FEED_LIMIT?: string;
}

export function apiBase(env: Env): string {
  return (env.JOBS_API_URL || 'https://api.stawi.org/opportunities').replace(/\/$/, '');
}

export function siteUrl(env: Env): string {
  return (env.SITE_URL || 'https://opportunities.stawi.org').replace(/\/$/, '');
}

/** Preview deployments (*.pages.dev) must never be indexed. */
export function isPreviewHost(url: URL): boolean {
  return url.hostname.endsWith('.pages.dev');
}

/** GET a discovery-API path with a short edge cache on the subrequest. */
export async function apiGet(env: Env, path: string, timeoutMs = 5000): Promise<Response> {
  return fetch(`${apiBase(env)}${path}`, {
    headers: { Accept: 'application/json' },
    signal: AbortSignal.timeout(timeoutMs),
    cf: { cacheTtlByStatus: { '200-299': 120, '404': 60, '500-599': 0 }, cacheEverything: true },
  } as RequestInit);
}

/** Extra edge-cache key part: empty in production; the test namespace in e2e. */
export function cacheNamespace(env: Env, request: Request): string {
  const header = env.E2E_CACHE_NS_HEADER;
  const ns = header ? request.headers.get(header) : null;
  return ns ? `&__ns=${encodeURIComponent(ns)}` : '';
}
