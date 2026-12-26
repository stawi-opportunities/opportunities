import { afterEach, describe, expect, it, vi } from 'vitest';

// The listing Functions render React on the server; these tests only touch
// the Worker's pay proxy, so the renderer is stubbed.
vi.mock('../../app/src/ssr/render', () => ({}));

import worker from '../../../worker/index';
import { checkoutUpstreamUrl, proxyCheckout } from '../../../worker/pay';

function stubFetch(handler: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>) {
  const fetchMock = vi.fn(handler);
  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('checkoutUpstreamUrl', () => {
  it.each([
    ['/pay/c/abc123', 'https://pay.stawi.org/c/abc123'],
    ['/pay/c/abc123/return', 'https://pay.stawi.org/c/abc123/return'],
    ['/pay/l/abc123', 'https://pay.stawi.org/l/abc123'],
    ['/pay/static/checkout.css?v=1', 'https://pay.stawi.org/static/checkout.css?v=1'],
    ['/pay/theme/1d4ed8fde68a.css', 'https://pay.stawi.org/theme/1d4ed8fde68a.css'],
    ['/pay?x=1', 'https://pay.stawi.org/?x=1'],
  ])('maps %s to %s', (path, want) => {
    expect(checkoutUpstreamUrl(new URL(`https://stawicv.com${path}`))?.toString()).toBe(want);
  });

  it.each(['/payment/c/abc123', '/paytrick/c/abc123', '/c/abc123', '/'])('leaves %s alone', (path) => {
    expect(checkoutUpstreamUrl(new URL(`https://stawicv.com${path}`))).toBeNull();
  });

  it('follows the configured origin and prefix, including a prefix on the origin', () => {
    const url = checkoutUpstreamUrl(new URL('https://example.com/checkout/v2/c/abc?q=1'), {
      PAY_CHECKOUT_ORIGIN: 'https://pay.internal/edge/',
      PAY_CHECKOUT_PREFIX: '/checkout/v2/',
    });
    expect(url?.toString()).toBe('https://pay.internal/edge/c/abc?q=1');
    expect(
      checkoutUpstreamUrl(new URL('https://example.com/pay/c/abc'), { PAY_CHECKOUT_PREFIX: '/checkout/v2' })
    ).toBeNull();
  });

  it('falls back to the safe default for an invalid configured prefix', () => {
    expect(checkoutUpstreamUrl(new URL('https://stawicv.com/pay/c/abc'), { PAY_CHECKOUT_PREFIX: '/../x' })?.toString()).toBe(
      'https://pay.stawi.org/c/abc'
    );
  });
});

describe('proxyCheckout', () => {
  it('forwards the stripped request, prefix header, cookie and the full response verbatim', async () => {
    const fetchMock = stubFetch(
      async () =>
        new Response('redirecting', {
          status: 303,
          headers: {
            Location: '/pay/c/abc123',
            'Set-Cookie': 'co_hints=xyz; Path=/pay; HttpOnly; Secure; SameSite=Lax',
            'Content-Security-Policy': "default-src 'none'; script-src 'self'",
            'X-Content-Type-Options': 'nosniff',
            'Cache-Control': 'no-store',
          },
        })
    );

    const request = new Request('https://stawicv.com/pay/c/abc123/pay?x=1', {
      method: 'POST',
      headers: {
        Cookie: 'co_hints=old; other=1',
        'Content-Type': 'application/x-www-form-urlencoded',
        Origin: 'https://stawicv.com',
        'X-Forwarded-Prefix': '/forged',
      },
      body: 'csrf=t&method=card',
    });
    const res = await proxyCheckout(request, {});

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [target, init] = fetchMock.mock.calls[0]!;
    expect(String(target)).toBe('https://pay.stawi.org/c/abc123/pay?x=1');
    expect(init?.method).toBe('POST');
    expect(init?.redirect).toBe('manual');
    const sent = new Headers(init?.headers);
    expect(sent.get('X-Forwarded-Prefix')).toBe('/pay');
    expect(sent.get('X-Forwarded-Host')).toBe('stawicv.com');
    expect(sent.get('X-Forwarded-Proto')).toBe('https');
    expect(sent.get('Cookie')).toBe('co_hints=old; other=1');
    expect(sent.get('Content-Type')).toBe('application/x-www-form-urlencoded');
    expect(sent.get('Origin')).toBe('https://stawicv.com');
    expect(sent.has('host')).toBe(false);

    expect(res?.status).toBe(303);
    expect(res?.headers.get('Location')).toBe('/pay/c/abc123');
    expect(res?.headers.get('Set-Cookie')).toBe('co_hints=xyz; Path=/pay; HttpOnly; Secure; SameSite=Lax');
    expect(res?.headers.get('Content-Security-Policy')).toBe("default-src 'none'; script-src 'self'");
    expect(res?.headers.get('X-Content-Type-Options')).toBe('nosniff');
    expect(res?.headers.get('Cache-Control')).toBe('no-store');
    expect(await res?.text()).toBe('redirecting');
  });

  it('forwards the request body and query for a session form POST', async () => {
    let received = '';
    const fetchMock = stubFetch(async (_input, init) => {
      received = await new Response(init?.body).text();
      return new Response('ok', { status: 200 });
    });
    const request = new Request('https://stawicv.com/pay/c/abc123/pay', {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: 'csrf=t&method=card',
    });
    const res = await proxyCheckout(request, {});
    expect(res?.status).toBe(200);
    expect(received).toBe('csrf=t&method=card');
    expect(String(fetchMock.mock.calls[0]![0])).toBe('https://pay.stawi.org/c/abc123/pay');
  });

  it('answers 502 without exposing upstream errors when checkout is unreachable', async () => {
    stubFetch(async () => {
      throw new Error('connect ECONNREFUSED');
    });
    const res = await proxyCheckout(new Request('https://stawicv.com/pay/c/abc123'), {});
    expect(res?.status).toBe(502);
    expect(res?.headers.get('Cache-Control')).toBe('no-store');
    expect(await res?.text()).toBe('Bad Gateway');
  });

  it('returns null off the checkout prefix', async () => {
    const fetchMock = stubFetch(async () => new Response('should not be called'));
    const res = await proxyCheckout(new Request('https://stawicv.com/jobs/x'), {});
    expect(res).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe('worker fetch for /pay', () => {
  const assets = {
    fetch: async () => new Response('asset', { status: 200 }),
  };
  const env = { ASSETS: assets, SITE_URL: 'https://stawicv.com' } as never;
  const ctx = { waitUntil: () => undefined, passThroughOnException: () => undefined } as never;

  it('proxies /pay paths before the site assets', async () => {
    const fetchMock = stubFetch(async () => new Response('<html>pay</html>', { status: 200 }));
    const res = await worker.fetch(new Request('https://stawicv.com/pay/c/abc123'), env, ctx);
    expect(res.status).toBe(200);
    expect(await res.text()).toBe('<html>pay</html>');
    expect(String(fetchMock.mock.calls[0]![0])).toBe('https://pay.stawi.org/c/abc123');
  });

  it('does not proxy a path that merely starts with the prefix text', async () => {
    const fetchMock = stubFetch(async () => new Response('should not be called'));
    const res = await worker.fetch(new Request('https://stawicv.com/payment/c/abc123'), env, ctx);
    expect(res.status).toBe(200);
    expect(await res.text()).toBe('asset');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('keeps the canonical www redirect in front of the proxy', async () => {
    const fetchMock = stubFetch(async () => new Response('should not be called'));
    const res = await worker.fetch(new Request('https://www.stawicv.com/pay/c/abc123?q=1'), env, ctx);
    expect(res.status).toBe(301);
    expect(res.headers.get('Location')).toBe('https://stawicv.com/pay/c/abc123?q=1');
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
