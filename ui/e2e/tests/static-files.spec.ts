import { readFileSync, readdirSync, statSync } from 'node:fs';
import { extname, join, relative } from 'node:path';
import { expect, test } from '../support/test';

// Pages applies _redirects BEFORE static files, so a splat rewrite such as
// `/ats/* /ats/ 200` also captures real files under that prefix (Hire's JS
// and CSS came back as the HTML shell). Every non-HTML file in the build
// must be served as itself.
const PUBLIC = new URL('../../public/', import.meta.url).pathname;
const TYPES: Record<string, RegExp> = {
  '.js': /javascript/,
  '.css': /text\/css/,
  '.xml': /xml/,
  '.svg': /image\/svg/,
  '.json': /json/,
  '.webmanifest': /manifest|json/,
  '.txt': /text\/plain/,
  '.png': /image\/png/,
  '.jpg': /image\/jpeg/,
  '.woff2': /font\/woff2|octet-stream/,
};

function files(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    return statSync(p).isDirectory() ? files(p) : [p];
  });
}

test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'HTTP only: once per run');

test('ATS redirects never use an /ats/* splat that swallows its assets', () => {
  const source = readFileSync(new URL('../../static/_redirects', import.meta.url), 'utf8');
  const rules = source
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith('#'));
  expect(rules.some((rule) => rule.startsWith('/ats/* '))).toBe(false);
  for (const path of [
    '/ats/invite',
    '/ats/jobs/',
    '/ats/jobs/*',
    '/ats/pipeline/',
    '/ats/pipeline/*',
    '/ats/settings/',
    '/ats/settings/*',
    '/ats/interviews/',
    '/ats/interviews/*',
    '/ats/auth/callback/',
  ]) {
    expect(rules.some((rule) => rule.startsWith(`${path} `)), path).toBe(true);
  }
});

test('every non-HTML build file under a rewritten prefix is served as itself', async ({ request }) => {
  const prefixes = ['ats', 'admin', 'jobs', 'scholarships', 'tenders', 'deals', 'funding', 'categories'];
  const wrong: string[] = [];
  let checked = 0;
  for (const prefix of prefixes) {
    let all: string[] = [];
    try {
      all = files(join(PUBLIC, prefix));
    } catch {
      continue;
    }
    for (const f of all) {
      const ext = extname(f);
      if (ext === '.html' || ext === '.map' || !TYPES[ext]) continue;
      const path = '/' + relative(PUBLIC, f);
      const res = await request.get(path, { maxRedirects: 0 });
      checked++;
      const type = res.headers()['content-type'] ?? '';
      if (res.status() !== 200 || !TYPES[ext]!.test(type)) wrong.push(`${path} → ${res.status()} ${type}`);
    }
  }
  expect(checked).toBeGreaterThan(1);
  expect(wrong).toEqual([]);
});

test('Hire (ATS) loads its JS and CSS and renders into #root', async ({ page, request }) => {
  const html = await (await request.get('/ats/')).text();
  const js = html.match(/src="?(\/ats\/assets\/[^" >]+\.js)/)?.[1];
  const css = html.match(/href="?(\/ats\/assets\/[^" >]+\.css)/)?.[1];
  expect(js && css).toBeTruthy();
  const jsRes = await request.get(js!);
  expect(jsRes.headers()['content-type']).toMatch(/javascript/);
  expect(await jsRes.text()).not.toMatch(/^\s*<!doctype/i);
  expect((await request.get(css!)).headers()['content-type']).toMatch(/text\/css/);

  // Hermetic: everything off-site is cut; the SPA still renders its shell.
  await page.route((u) => u.hostname !== '127.0.0.1' && u.hostname !== 'localhost', (r) => r.abort());
  for (const path of ['/ats/', '/ats/jobs/123', '/ats/auth/callback/']) {
    await page.goto(path);
    await expect(page.locator('#root > *').first()).toBeAttached();
  }
});
