import { describe, expect, it } from 'vitest';
import { canonicalRedirect, siteUrl } from '../../../functions/_lib/env';

// The middleware's whole decision: which hosts move to SITE_URL, with what
// status and Location, and which are served as they are.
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
    ['https://opportunities.stawi.org/', 'https://stawicv.com/'],
    ['https://opportunities.stawi.org/jobs/data-analyst-1/?utm_source=x&q=a%20b', 'https://stawicv.com/jobs/data-analyst-1/?utm_source=x&q=a%20b'],
    ['https://jobs.stawi.org/categories/devops/?page=2', 'https://stawicv.com/categories/devops/?page=2'],
    ['https://www.stawicv.com/pricing/', 'https://stawicv.com/pricing/'],
    ['https://OPPORTUNITIES.stawi.org/ats/auth/callback/?code=c&state=s', 'https://stawicv.com/ats/auth/callback/?code=c&state=s'],
    // Dot segments are already resolved by URL parsing, as for any request.
    ['https://opportunities.stawi.org/jobs/%2e/', 'https://stawicv.com/jobs/'],
    ['https://opportunities.stawi.org/search/?q=%3Cscript%3E#frag', 'https://stawicv.com/search/?q=%3Cscript%3E'],
  ])('%s moves permanently to %s', (from, to) => {
    const res = redirect(from);
    expect(res?.status).toBe(301);
    expect(res?.headers.get('Location')).toBe(to);
    expect(res?.headers.get('Cache-Control')).toBe('public, max-age=3600');
  });

  it('keeps the method for anything but GET and HEAD (308)', () => {
    expect(redirect('https://opportunities.stawi.org/x', 'HEAD')?.status).toBe(301);
    expect(redirect('https://opportunities.stawi.org/x', 'POST')?.status).toBe(308);
    expect(redirect('https://opportunities.stawi.org/x', 'PUT')?.status).toBe(308);
  });

  it.each([
    'https://stawicv.com/jobs/',
    'https://stawicv.com:443/',
    'https://opportunities-abc.pages.dev/',
    'https://main.opportunities.pages.dev/jobs/',
    'http://127.0.0.1:8788/jobs/',
    'http://localhost:1313/',
    'https://stawi.org/',
    'https://api.stawi.org/opportunities/',
    'https://evil-opportunities.stawi.org/',
  ])('%s is served as it is', (url) => {
    expect(redirect(url)).toBeNull();
  });

  it('never loops: the canonical host does not redirect even when listed as legacy', () => {
    const e = { SITE_URL: 'https://opportunities.stawi.org', LEGACY_HOSTS: 'opportunities.stawi.org,stawicv.com' };
    expect(redirect('https://opportunities.stawi.org/jobs/', 'GET', e)).toBeNull();
    const back = redirect('https://stawicv.com/jobs/?a=1', 'GET', e);
    expect(back?.headers.get('Location')).toBe('https://opportunities.stawi.org/jobs/?a=1');
    // Following the redirect lands on a host that is served.
    expect(redirect(back!.headers.get('Location')!, 'GET', e)).toBeNull();
  });

  it('LEGACY_HOSTS replaces the default list (trimmed, case-insensitive, empty entries ignored)', () => {
    const e = { LEGACY_HOSTS: ' Old.Example.test , ,' };
    expect(redirect('https://old.example.test/a?b=1', 'GET', e)?.headers.get('Location')).toBe('https://stawicv.com/a?b=1');
    expect(redirect('https://opportunities.stawi.org/', 'GET', e)).toBeNull();
    expect(redirect('https://www.stawicv.com/', 'GET', { LEGACY_HOSTS: '' })?.status).toBe(301);
  });
});
