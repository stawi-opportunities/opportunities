import { describe, expect, it } from 'vitest';
import { canonicalRedirect, siteUrl } from '../../../functions/_lib/env';

// The middleware's whole decision: www moves to the apex on SITE_URL with
// the same path and query; every other host is served as it is.
const env = {} as never;

function redirect(url: string, method = 'GET', e: object = env) {
  return canonicalRedirect(new Request(url, { method }), e as never);
}

describe('siteUrl', () => {
  it('defaults to the stawicv.com apex and drops a trailing slash', () => {
    expect(siteUrl(env)).toBe('https://stawicv.com');
    expect(siteUrl({ SITE_URL: 'https://example.test/' } as never)).toBe('https://example.test');
  });
});

describe('canonicalRedirect', () => {
  it.each([
    ['https://www.stawicv.com/', 'https://stawicv.com/'],
    ['https://www.stawicv.com/jobs/data-analyst-1/?utm_source=x&q=a%20b', 'https://stawicv.com/jobs/data-analyst-1/?utm_source=x&q=a%20b'],
    ['https://WWW.StawiCV.com/ats/auth/callback/?code=c&state=s', 'https://stawicv.com/ats/auth/callback/?code=c&state=s'],
    // Dot segments are already resolved by URL parsing, as for any request.
    ['https://www.stawicv.com/jobs/%2e/', 'https://stawicv.com/jobs/'],
    ['https://www.stawicv.com/search/?q=%3Cscript%3E#frag', 'https://stawicv.com/search/?q=%3Cscript%3E'],
  ])('%s moves permanently to %s', (from, to) => {
    const res = redirect(from);
    expect(res?.status).toBe(301);
    expect(res?.headers.get('Location')).toBe(to);
    expect(res?.headers.get('Cache-Control')).toBe('public, max-age=3600');
  });

  it('keeps the method for anything but GET and HEAD (308)', () => {
    expect(redirect('https://www.stawicv.com/x', 'HEAD')?.status).toBe(301);
    expect(redirect('https://www.stawicv.com/x', 'POST')?.status).toBe(308);
    expect(redirect('https://www.stawicv.com/x', 'PUT')?.status).toBe(308);
  });

  it.each([
    'https://stawicv.com/jobs/',
    'https://stawicv.com:443/',
    // The old host was cut off (no DNS, no Pages domain): nothing redirects it.
    'https://opportunities.stawi.org/jobs/',
    'https://jobs.stawi.org/',
    'https://www.opportunities.stawi.org/',
    'https://opportunities-abc.pages.dev/',
    'http://127.0.0.1:8788/jobs/',
    'http://localhost:1313/',
    'https://wwwstawicv.com/',
    'https://www.stawicv.com.evil.test/',
  ])('%s is served as it is', (url) => {
    expect(redirect(url)).toBeNull();
  });

  it('follows SITE_URL and never loops', () => {
    const e = { SITE_URL: 'https://example.test' };
    const res = redirect('https://www.example.test/a?b=1', 'GET', e);
    expect(res?.headers.get('Location')).toBe('https://example.test/a?b=1');
    expect(redirect(res!.headers.get('Location')!, 'GET', e)).toBeNull();
    expect(redirect('https://www.stawicv.com/', 'GET', e)).toBeNull();
  });
});
