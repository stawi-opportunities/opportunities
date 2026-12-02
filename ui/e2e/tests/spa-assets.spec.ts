import { expect, test } from '@playwright/test';

// Pages applies _redirects before static files, so an SPA splat such as
// `/ats/* /ats/ 200` can answer a script request with the HTML shell. Every
// SPA's assets must come back as what they are.
const SHELLS: [string, RegExp][] = [
  ['/jobs/', /(?:src|href)=["']?(\/app\/assets\/[^"' >]+\.(js|css))/g],
  ['/ats/', /(?:src|href)=["']?(\/ats\/assets\/[^"' >]+\.(js|css))/g],
  ['/admin/', /(?:src|href)=["']?(\/admin-app\/assets\/[^"' >]+\.(js|css))/g],
];

test.describe('SPA assets', () => {
  test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'once is enough');

  for (const [shell, re] of SHELLS) {
    test(`${shell}: every script and stylesheet is served as itself`, async ({ request }) => {
      const html = await (await request.get(shell)).text();
      const assets = [...html.matchAll(re)];
      expect(assets.length, `no assets referenced by ${shell}`).toBeGreaterThan(0);
      for (const [, url, ext] of assets) {
        const res = await request.get(url!);
        expect(res.status(), url).toBe(200);
        expect(res.headers()['content-type'], url).toMatch(ext === 'js' ? /javascript/ : /text\/css/);
      }
    });
  }

  test('a deep /ats/ link still gets the shell', async ({ request }) => {
    const res = await request.get('/ats/jobs/123', { maxRedirects: 0 });
    expect(res.status()).toBe(200);
    expect(res.headers()['content-type']).toContain('text/html');
  });
});
