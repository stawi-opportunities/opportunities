// No-JS contract against a deployed site (a Cloudflare Pages preview or
// production): the SPA rewrites for /ats/* and /admin/* must never swallow
// the apps' own assets. Run after a deploy:
//   BASE_URL=https://<branch>.opportunities-dev.pages.dev npm run contract
// The same assertion runs in CI against `wrangler pages dev` (tests/hire.spec.ts).
import { test } from 'node:test';
import assert from 'node:assert/strict';

const BASE = (process.env.BASE_URL || '').replace(/\/$/, '');

for (const [app, path] of [
  ['Hire', '/ats/'],
  ['admin', '/admin/'],
]) {
  test(`${app}: scripts and styles are served as such, not as the HTML shell`, { skip: !BASE && 'set BASE_URL' }, async () => {
    const html = await (await fetch(BASE + path)).text();
    const assets = [...html.matchAll(/(?:src|href)=["']?(\/(?:ats|admin-app|admin)\/[^"' >]+\.(js|css))/g)];
    assert.ok(assets.length > 0, `no assets referenced by ${path}`);
    for (const [, url, ext] of assets) {
      const res = await fetch(BASE + url);
      assert.equal(res.status, 200, url);
      const type = res.headers.get('content-type') || '';
      assert.match(type, ext === 'js' ? /javascript/ : /text\/css/, `${url} served as ${type}`);
    }
  });
}
