import { describe, expect, it, vi } from 'vitest';

// The listing Functions render React on the server; these tests only touch
// static paths, so the renderer (and react-dom, not installed here) is stubbed.
vi.mock('../../app/src/ssr/render', () => ({}));
import { cacheSafe, permanentSlashRedirect } from '../../../worker/cache';
import worker from '../../../worker/index';

// The Worker serves the Hugo build from ASSETS, where _headers marks hashed
// output immutable for a year. Only a real hashed 200 asset may keep that.
const IMMUTABLE = 'public, max-age=31536000, immutable';

function res(status: number, type: string, cc?: string, body: string | null = 'x') {
  const headers: Record<string, string> = { 'Content-Type': type };
  if (cc) headers['Cache-Control'] = cc;
  return new Response(status === 304 ? null : body, { status, headers });
}

describe('cacheSafe', () => {
  it.each([
    ['a missing hashed file (404 page)', res(404, 'text/html; charset=utf-8', IMMUTABLE), 'no-store'],
    ['an HTML rewrite under a hashed path', res(200, 'text/html; charset=utf-8', IMMUTABLE), 'no-store'],
    ['a 206 of HTML under a hashed path', res(206, 'text/html', IMMUTABLE), 'no-store'],
    ['any error answer', res(500, 'text/plain', 'public, max-age=60'), 'no-store'],
    ['a 404 without Cache-Control', res(404, 'text/html'), 'no-store'],
  ])('stops caching %s', (_name, input, want) => {
    expect(cacheSafe(input).headers.get('Cache-Control')).toBe(want);
  });

  it.each([
    ['a real hashed asset', res(200, 'text/javascript', IMMUTABLE), IMMUTABLE],
    ['a range answer (206) for a hashed asset', res(206, 'text/javascript', IMMUTABLE), IMMUTABLE],
    ['a 304 for a hashed asset', res(304, 'text/javascript', IMMUTABLE), IMMUTABLE],
    ['a page with the revalidate default', res(200, 'text/html', 'public, max-age=0, must-revalidate'), 'public, max-age=0, must-revalidate'],
    ['a page with no Cache-Control', res(200, 'text/html'), null],
    ['a redirect', res(301, 'text/plain', 'public, max-age=3600'), 'public, max-age=3600'],
    ['an image', res(200, 'image/png', 'public, max-age=86400, stale-while-revalidate=604800'), 'public, max-age=86400, stale-while-revalidate=604800'],
  ])('leaves %s alone', (_name, input, want) => {
    const out = cacheSafe(input);
    expect(out).toBe(input);
    expect(out.headers.get('Cache-Control')).toBe(want);
  });

  it('keeps the status, body and other headers when it rewrites', async () => {
    const input = new Response('<h1>Not found</h1>', {
      status: 404,
      headers: { 'Content-Type': 'text/html', 'Cache-Control': IMMUTABLE, 'X-Content-Type-Options': 'nosniff' },
    });
    const out = cacheSafe(input);
    expect(out.status).toBe(404);
    expect(out.headers.get('X-Content-Type-Options')).toBe('nosniff');
    expect(await out.text()).toBe('<h1>Not found</h1>');
  });
});

describe('worker fetch', () => {
  // ASSETS as Workers static assets answer: _headers applied to everything.
  const assets = {
    fetch: async (req: Request) => {
      const path = new URL(req.url).pathname;
      if (path === '/app/assets/main-abc123.js') return res(200, 'text/javascript', IMMUTABLE);
      if (path.startsWith('/app/assets/')) return res(404, 'text/html; charset=utf-8', IMMUTABLE);
      if (path === '/about/') return res(200, 'text/html; charset=utf-8');
      return res(404, 'text/html; charset=utf-8');
    },
  };
  const env = { ASSETS: assets, SITE_URL: 'https://stawicv.com' } as never;
  const ctx = { waitUntil: () => undefined, passThroughOnException: () => undefined } as never;
  const get = (path: string) => worker.fetch(new Request(`https://stawicv.com${path}`), env, ctx);

  it('serves a hashed asset as immutable and a missing one as no-store', async () => {
    expect((await get('/app/assets/main-abc123.js')).headers.get('Cache-Control')).toBe(IMMUTABLE);
    const miss = await get('/app/assets/does-not-exist-0000.js');
    expect(miss.status).toBe(404);
    expect(miss.headers.get('Cache-Control')).toBe('no-store');
  });

  it('leaves an ordinary page as the assets serve it', async () => {
    const page = await get('/about/');
    expect(page.status).toBe(200);
    expect(page.headers.get('Cache-Control')).toBeNull();
  });
});

describe('_routes.json on the Worker', () => {
  it('keeps hashed output and static media away from the Functions', async () => {
    const { excludedFromFunctions } = await import('../../../worker/routes');
    expect(excludedFromFunctions('/app/assets/main-abc.js')).toBe(true);
    expect(excludedFromFunctions('/favicon.svg')).toBe(true);
    expect(excludedFromFunctions('/images/logo.png')).toBe(true);
    expect(excludedFromFunctions('/jobs/')).toBe(false);
    expect(excludedFromFunctions('/favicon.svg.html')).toBe(false);
    expect(excludedFromFunctions('/app/')).toBe(false);
  });

  it('serves static media on www without the canonical redirect', async () => {
    const assets = { fetch: async () => res(200, 'image/svg+xml', 'public, max-age=86400') };
    const out = await worker.fetch(
      new Request('https://www.stawicv.com/favicon.svg'),
      { ASSETS: assets, SITE_URL: 'https://stawicv.com' } as never,
      { waitUntil: () => undefined, passThroughOnException: () => undefined } as never
    );
    expect(out.status).toBe(200);
    expect(out.headers.get('Content-Type')).toBe('image/svg+xml');
  });

  it('still redirects a www page to the apex', async () => {
    const assets = { fetch: async () => res(200, 'text/html') };
    const out = await worker.fetch(
      new Request('https://www.stawicv.com/about/'),
      { ASSETS: assets, SITE_URL: 'https://stawicv.com' } as never,
      { waitUntil: () => undefined, passThroughOnException: () => undefined } as never
    );
    expect(out.status).toBe(301);
    expect(out.headers.get('Location')).toBe('https://stawicv.com/about/');
  });
});

describe('permanentSlashRedirect', () => {
  const redirect = (status: number, location: string) =>
    new Response(null, { status, headers: { Location: location, 'X-Kept': '1' } });

  it.each([
    ['/about', '/about/'],
    ['/about', 'https://stawicv.com/about/'],
    ['/about/index.html', '/about/'],
    ['/about.html', '/about'],
    ['/about.html', '/about/'],
    ['/pricing?plan=a', '/pricing/?plan=a'],
  ])('makes the assets 307 %s -> %s permanent (308)', (from, to) => {
    const out = permanentSlashRedirect(redirect(307, to), `https://stawicv.com${from}`);
    expect(out.status).toBe(308);
    expect(out.headers.get('Location')).toBe(to);
    expect(out.headers.get('X-Kept')).toBe('1');
  });

  it.each([
    ['another page', '/about', 307, '/contact/'],
    ['another host', '/about', 307, 'https://example.test/about/'],
    ['a changed query', '/pricing?plan=a', 307, '/pricing/?plan=b'],
    ['a 302', '/about', 302, '/about/'],
    ['a 301', '/about', 301, '/about/'],
  ])('leaves %s alone', (_name, from, status, to) => {
    const input = redirect(status, to);
    expect(permanentSlashRedirect(input, `https://stawicv.com${from}`)).toBe(input);
  });

  it('applies to what the Worker serves', async () => {
    const assets = {
      fetch: async () => new Response(null, { status: 307, headers: { Location: '/about/' } }),
    };
    const out = await worker.fetch(
      new Request('https://stawicv.com/about'),
      { ASSETS: assets, SITE_URL: 'https://stawicv.com' } as never,
      { waitUntil: () => undefined, passThroughOnException: () => undefined } as never
    );
    expect(out.status).toBe(308);
    expect(out.headers.get('Location')).toBe('/about/');
  });
});
