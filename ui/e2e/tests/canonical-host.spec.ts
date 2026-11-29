import { expect, test } from '../support/test';

// functions/_middleware.ts on the real Pages runtime (wrangler pages dev):
// a request whose Host is www.<site> gets a 301 to the same path and query on
// SITE_URL (the --binding in playwright.config.ts) before any static file,
// _redirects rule or Function answers. Every other host is served as usual.
// _routes.json keeps hashed assets and media off Functions.
test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'HTTP only: once per run');

const SITE = 'https://stawicv.com';

for (const host of ['www.stawicv.com']) {
  test(`${host} redirects every page to the same path on ${SITE}`, async ({ request }) => {
    const paths = [
      '/',
      '/pricing/',
      '/jobs/?q=data%20analyst&page=2',
      '/jobs/data-analyst-1/',
      '/categories/devops/',
      '/sitemap.xml',
      '/ats/auth/callback/?code=abc&state=xyz',
      '/auth/callback/?code=abc&state=xyz',
      '/no-such-page/',
    ];
    for (const path of paths) {
      const res = await request.get(path, { headers: { Host: host }, maxRedirects: 0 });
      expect(res.status(), `${host}${path}`).toBe(301);
      expect(res.headers()['location'], `${host}${path}`).toBe(`${SITE}${path}`);
    }
    const post = await request.post('/jobs/', { headers: { Host: host }, maxRedirects: 0, data: 'a=1' });
    expect(post.status()).toBe(308);
    expect(post.headers()['location']).toBe(`${SITE}/jobs/`);
  });
}

test('the canonical host and every other host are served, never redirected', async ({ request }) => {
  for (const host of [undefined, 'stawicv.com', 'opportunities-abc.pages.dev', 'opportunities.stawi.org']) {
    const headers = host ? { Host: host } : undefined;
    for (const path of ['/', '/jobs/', '/pricing/']) {
      const res = await request.get(path, { headers, maxRedirects: 0 });
      expect(res.status(), `${host ?? 'test server'}${path}`).toBe(200);
      expect(res.headers()['location']).toBeUndefined();
    }
  }
});

test('static media skip the middleware (_routes.json) and are served on www', async ({ request }) => {
  const res = await request.get('/favicon.svg', { headers: { Host: 'www.stawicv.com' }, maxRedirects: 0 });
  expect(res.status()).toBe(200);
  expect(res.headers()['content-type']).toMatch(/image\/svg/);
});
