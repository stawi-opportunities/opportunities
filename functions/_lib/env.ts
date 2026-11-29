export interface Env {
  /** Static assets of the Pages project (the Hugo build). */
  ASSETS: Fetcher;
  /** Discovery API base, default https://api.stawi.org/opportunities. */
  JOBS_API_URL?: string;
  /** Canonical site origin, default https://opportunities.stawi.org. */
  SITE_URL?: string;
  /** Tests only: API pages per sitemap chunk (default 20). */
  SITEMAP_PAGES_PER_CHUNK?: string;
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
