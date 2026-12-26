export interface Env {
  /** Static assets of the Pages project (the Hugo build). */
  ASSETS: Fetcher;
  /** Discovery API base, default https://api.stawi.org/opportunities. */
  JOBS_API_URL?: string;
  /** Canonical site origin, default https://stawicv.com. The one place the public host is set. */
  SITE_URL?: string;
  /** Hosted checkout origin proxied under PAY_CHECKOUT_PREFIX, default https://pay.stawi.org. */
  PAY_CHECKOUT_ORIGIN?: string;
  /** Public path prefix of the hosted checkout proxy, default /pay. */
  PAY_CHECKOUT_PREFIX?: string;
  /**
   * Tests only: name of a request header whose value is added to every
   * edge-cache key, so parallel tests never share cached pages. Unset in
   * production.
   */
  E2E_CACHE_NS_HEADER?: string;
  /** Tests only: sitemap feed page size = URLs per chunk (default 5000). */
  SITEMAP_FEED_LIMIT?: string;
  /**
   * Tests only: the clock (epoch ms) pages are rendered at, so the e2e
   * fixtures' dates ("28 days left") read the same on the server as in the
   * browser, whose clock the tests fix. Unset in production.
   */
  E2E_NOW?: string;
  /**
   * Tests only: seed for the home page's random pick of jobs, so baselines
   * never change. Unset in production, where every visit draws its own.
   */
  E2E_SEED?: string;
}

/** Now, for rendering dates into a page: E2E_NOW in tests, else the clock. */
export function serverNow(env: Env): number {
  const fixed = Number(env.E2E_NOW);
  return env.E2E_NOW && Number.isFinite(fixed) ? fixed : Date.now();
}

export function apiBase(env: Env): string {
  return (env.JOBS_API_URL || 'https://api.stawi.org/opportunities').replace(/\/$/, '');
}

export function siteUrl(env: Env): string {
  return (env.SITE_URL || 'https://stawicv.com').replace(/\/$/, '');
}

/**
 * The permanent redirect for a request on www.<site host>: the same path and
 * query on SITE_URL. The Cloudflare edge already redirects www; this keeps
 * the apex canonical if that rule is ever removed. Any other host (the
 * canonical one, *.pages.dev previews, localhost) gets null and is served
 * as usual, so the redirect cannot loop.
 *
 * GET and HEAD get 301; other methods get 308 so a form POST is not turned
 * into a GET. The redirect is cached for an hour only: browsers keep an
 * uncached 301 for good.
 */
export function canonicalRedirect(request: Request, env: Env): Response | null {
  const url = new URL(request.url);
  const site = new URL(siteUrl(env));
  if (url.hostname.toLowerCase() !== `www.${site.hostname}`) return null;
  const location = `${site.origin}${url.pathname}${url.search}`;
  const status = request.method === 'GET' || request.method === 'HEAD' ? 301 : 308;
  return new Response(null, {
    status,
    headers: { Location: location, 'Cache-Control': 'public, max-age=3600' },
  });
}

/** Preview deployments (*.pages.dev) must never be indexed. */
export function isPreviewHost(url: URL): boolean {
  return url.hostname.endsWith('.pages.dev');
}

/**
 * GET a discovery-API path with a short edge cache on the subrequest. API
 * redirects are followed: a merged duplicate's detail answers with its
 * survivor's record.
 */
export async function apiGet(env: Env, path: string, timeoutMs = 5000): Promise<Response> {
  return fetch(`${apiBase(env)}${path}`, {
    redirect: 'follow',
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
