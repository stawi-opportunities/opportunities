export interface Env {
  /** Static assets of the Pages project (the Hugo build). */
  ASSETS: Fetcher;
  /** Discovery API base, default https://api.stawi.org/opportunities. */
  JOBS_API_URL?: string;
  /**
   * Comma-separated hosts that used to serve the site. A request on one of
   * them is redirected to the same path on SITE_URL. Default: the stawi.org
   * names the site had before stawicv.com.
   */
  LEGACY_HOSTS?: string;
  /** Canonical site origin, default https://stawicv.com. The one place the public host is set. */
  SITE_URL?: string;
  /**
   * Tests only: name of a request header whose value is added to every
   * edge-cache key, so parallel tests never share cached pages. Unset in
   * production.
   */
  E2E_CACHE_NS_HEADER?: string;
  /** Tests only: API pages per sitemap chunk (default 5). */
  SITEMAP_PAGES_PER_CHUNK?: string;
}

export function apiBase(env: Env): string {
  return (env.JOBS_API_URL || 'https://api.stawi.org/opportunities').replace(/\/$/, '');
}

export function siteUrl(env: Env): string {
  return (env.SITE_URL || 'https://stawicv.com').replace(/\/$/, '');
}

const DEFAULT_LEGACY_HOSTS = 'opportunities.stawi.org,jobs.stawi.org';

/**
 * The permanent redirect for a request on a host that is not the canonical
 * one: www.<site host> and LEGACY_HOSTS move to the same path and query on
 * SITE_URL. Any other host (the canonical one, *.pages.dev previews,
 * localhost) gets null and is served as usual, so the redirect cannot loop:
 * the canonical host never redirects, even when it is also listed as legacy.
 *
 * GET and HEAD get 301; other methods get 308 so a form POST is not turned
 * into a GET. The redirect is cached for an hour only: browsers keep an
 * uncached 301 for good, which would make the move impossible to undo.
 */
export function canonicalRedirect(request: Request, env: Env): Response | null {
  const url = new URL(request.url);
  const site = new URL(siteUrl(env));
  const host = url.hostname.toLowerCase();
  if (host === site.hostname) return null;
  const aliases = new Set([`www.${site.hostname}`, ...hostList(env.LEGACY_HOSTS ?? DEFAULT_LEGACY_HOSTS)]);
  if (!aliases.has(host)) return null;
  const location = `${site.origin}${url.pathname}${url.search}`;
  const status = request.method === 'GET' || request.method === 'HEAD' ? 301 : 308;
  return new Response(null, {
    status,
    headers: { Location: location, 'Cache-Control': 'public, max-age=3600' },
  });
}

function hostList(raw: string): string[] {
  return raw
    .split(',')
    .map((h) => h.trim().toLowerCase())
    .filter(Boolean);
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
