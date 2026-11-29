import { expect, test } from '@playwright/test';

// _headers marks hashed build output immutable for a year. An HTML answer
// (a rewrite, the 404 page) under such a name must never carry it, or a
// browser would keep the wrong body for a year under that hashed URL.
test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'HTTP only: once per run');

test('real hashed assets are immutable; HTML and misses never are', async ({ request }) => {
  const home = await (await request.get('/jobs/')).text();
  const ats = await (await request.get('/ats/')).text();
  const real = [
    home.match(/src="?(\/app\/assets\/main-[^" >]+\.js)/)?.[1],
    ats.match(/src="?(\/ats\/assets\/[^" >]+\.js)/)?.[1],
  ];
  for (const path of real) {
    expect(path).toBeTruthy();
    const res = await request.get(path!);
    expect(res.status()).toBe(200);
    expect(res.headers()['content-type']).toMatch(/javascript/);
    expect(res.headers()['cache-control']).toContain('immutable');
  }

  const htmlOrMiss = [
    '/', '/jobs/', '/ats/', '/ats/jobs/1', '/admin/sources', '/login/',
    '/app/assets/does-not-exist-0000.js', '/ats/assets/does-not-exist-0000.js',
    '/admin-app/assets/does-not-exist-0000.js', '/jobs/no-such-job-anywhere/',
  ];
  const bad: string[] = [];
  for (const path of htmlOrMiss) {
    const res = await request.get(path, { maxRedirects: 0 });
    const type = res.headers()['content-type'] ?? '';
    const cc = res.headers()['cache-control'] ?? '';
    if ((res.status() !== 200 || type.includes('text/html')) && cc.includes('immutable')) {
      bad.push(`${path} ${res.status()} ${type} ${cc}`);
    }
  }
  expect(bad).toEqual([]);
});

// /jobs/%2e/ and /jobs/%2e%2e/: the Workers runtime normalises dot segments
// (RFC 3986) before Functions run, so they ARE /jobs/ and / (verified with
// curl --path-as-is; a Function only sees the normalised URL). What matters
// is that they never present as a separate page: they carry the canonical
// of the normalised URL. (Playwright's client normalises too.)
test('dot-segment URLs resolve to the normalised page and its canonical', async ({ request }) => {
  for (const [path, canonical] of [
    ['/jobs/%2e/', 'https://opportunities.stawi.org/jobs/'],
    ['/scholarships/%2e/', 'https://opportunities.stawi.org/scholarships/'],
  ]) {
    const html = await (await request.get(path)).text();
    expect(html, path).toContain(canonical);
    expect(html, path).toMatch(/<link rel="?canonical"?/);
  }
});
