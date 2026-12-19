import { expect, test } from '../support/test';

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

test('server-rendered pages preload the stylesheet in a Link header (Early Hints)', async ({ request }) => {
  for (const path of ['/jobs/', '/jobs/enterprise-project-manager-at-canonical-2deb8f55/']) {
    const res = await request.get(path);
    expect(res.headers()['link'], path).toMatch(/^<\/css\/main\.css\?v=[0-9a-f]+>; rel=preload; as=style/);
  }
});

// The default listing is ordered by the visitor's country: every copy of
// it (a visitor's country, or the plain order) goes out private, so no
// URL-keyed shared cache serves one order to everyone. Only a copy for a
// known country carries data-near; a filtered page stays public.
test('the visitor-ordered listing is private; filtered pages stay public', async ({ request }) => {
  const generic = await request.get('/jobs/', { headers: { 'x-e2e-cache-ns': `near-${Date.now()}` } });
  expect(generic.status()).toBe(200);
  expect(generic.headers()['cache-control']).toMatch(/^private/);
  const genericBody = await generic.text();
  expect(genericBody).toContain('</html>');
  expect(genericBody).not.toContain('data-near=');

  const kenya = await request.get('/jobs/', {
    headers: { 'cf-ipcountry': 'KE', 'x-e2e-cache-ns': `near-ke-${Date.now()}` },
  });
  expect(kenya.status()).toBe(200);
  expect(kenya.headers()['cache-control']).toMatch(/^private/);
  expect(await kenya.text()).toContain('data-near="KE"');

  const filtered = await request.get('/jobs/?q=driver', {
    headers: { 'cf-ipcountry': 'KE', 'x-e2e-cache-ns': `near-q-${Date.now()}` },
  });
  expect(filtered.status()).toBe(200);
  expect(filtered.headers()['cache-control'] ?? '').not.toMatch(/^private/);
  expect(await filtered.text()).not.toContain('data-near=');
});
