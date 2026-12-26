// Proxies the hosted checkout under a product path prefix (stawicv.com/pay
// -> pay.stawi.org) so the payer stays on the product's domain. The prefix
// is stripped before forwarding and sent as X-Forwarded-Prefix so checkout's
// own error pages know where their assets live.

export const DEFAULT_PAY_CHECKOUT_ORIGIN = 'https://pay.stawi.org';
export const DEFAULT_PAY_CHECKOUT_PREFIX = '/pay';
export const FORWARDED_PREFIX_HEADER = 'X-Forwarded-Prefix';

export interface PayProxyEnv {
  PAY_CHECKOUT_ORIGIN?: string;
  PAY_CHECKOUT_PREFIX?: string;
}

/** Canonical public prefix (no trailing slash, always starting with /). */
export function checkoutPrefix(env: PayProxyEnv = {}): string {
  const raw = (env.PAY_CHECKOUT_PREFIX || DEFAULT_PAY_CHECKOUT_PREFIX).trim();
  const trimmed = raw.replace(/\/+$/, '');
  if (!trimmed || trimmed === '/') return '/';
  if (!trimmed.startsWith('/') || trimmed.includes('//') || /[?#\\]/.test(trimmed)) {
    return DEFAULT_PAY_CHECKOUT_PREFIX;
  }
  const segments = trimmed.slice(1).split('/');
  if (segments.some((s) => !s || s === '.' || s === '..')) {
    return DEFAULT_PAY_CHECKOUT_PREFIX;
  }
  return trimmed;
}

/** True for the prefix itself and every path below it (not /payment). */
export function isCheckoutPath(pathname: string, prefix: string): boolean {
  if (prefix === '/') return pathname.startsWith('/');
  return pathname === prefix || pathname.startsWith(`${prefix}/`);
}

/** The upstream checkout URL for a public request, or null off the prefix. */
export function checkoutUpstreamUrl(requestUrl: URL, env: PayProxyEnv = {}): URL | null {
  const prefix = checkoutPrefix(env);
  if (!isCheckoutPath(requestUrl.pathname, prefix)) return null;

  let origin: URL;
  try {
    origin = new URL((env.PAY_CHECKOUT_ORIGIN || DEFAULT_PAY_CHECKOUT_ORIGIN).trim());
  } catch {
    origin = new URL(DEFAULT_PAY_CHECKOUT_ORIGIN);
  }
  if (origin.protocol !== 'https:' && origin.protocol !== 'http:') {
    origin = new URL(DEFAULT_PAY_CHECKOUT_ORIGIN);
  }

  const upstream = new URL(origin.toString());
  const prefixBase = origin.pathname.replace(/\/+$/, '');
  const rest = prefix === '/' ? requestUrl.pathname : requestUrl.pathname.slice(prefix.length);
  upstream.pathname = `${prefixBase}${rest || '/'}`;
  upstream.search = requestUrl.search;
  upstream.hash = '';
  return upstream;
}

/**
 * Proxies a request under the checkout prefix to the checkout service.
 * Returns null when the request is not under the prefix (the Worker's own
 * routes continue normally). The response (redirects, cookies, CSP and every
 * other header) is passed through as checkout sent it.
 */
export async function proxyCheckout(request: Request, env: PayProxyEnv = {}): Promise<Response | null> {
  const requestUrl = new URL(request.url);
  const upstream = checkoutUpstreamUrl(requestUrl, env);
  if (!upstream) return null;
  const prefix = checkoutPrefix(env);

  const headers = new Headers(request.headers);
  headers.delete('host');
  headers.delete('content-length');
  headers.set(FORWARDED_PREFIX_HEADER, prefix);
  headers.set('X-Forwarded-Host', requestUrl.host);
  headers.set('X-Forwarded-Proto', requestUrl.protocol.replace(/:$/, ''));

  const init: RequestInit = {
    method: request.method,
    headers,
    redirect: 'manual',
  };
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    init.body = request.body;
  }

  let upstreamResponse: Response;
  try {
    upstreamResponse = await fetch(upstream.toString(), init);
  } catch {
    return new Response('Bad Gateway', {
      status: 502,
      headers: { 'Content-Type': 'text/plain; charset=utf-8', 'Cache-Control': 'no-store' },
    });
  }

  return new Response(upstreamResponse.body, {
    status: upstreamResponse.status,
    statusText: upstreamResponse.statusText,
    headers: upstreamResponse.headers,
  });
}
