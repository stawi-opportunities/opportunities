import { describe, expect, it } from 'vitest';
import {
  forVisitor,
  isListVariant,
  islandSearch,
  nearCacheKey,
  stylesheetPreload,
  visitorCacheKey,
  visitorNear,
} from '../../../functions/_lib/build';
import { categorySlugFromPath } from '../../app/src/components/listing/listingState';

describe('list page cache key params', () => {
  it('keeps only the params the islands read, in a fixed order', () => {
    expect(islandSearch(new URL('https://x/jobs/?utm_source=wa&page=2&cursor=abc&fbclid=1'))).toBe(
      '?cursor=abc&page=2'
    );
    expect(islandSearch(new URL('https://x/categories/education/?kind=scholarship&ref=x'))).toBe(
      '?kind=scholarship'
    );
  });

  it('keeps every param that changes the results', () => {
    const u = new URL(
      'https://x/jobs/?utm_source=x&category=data&seniority=senior&remote_type=remote&employment_type=full_time&country=ke&sort=recent&l=Nairobi&q=nurse'
    );
    expect(islandSearch(u)).toBe(
      '?q=nurse&l=Nairobi&sort=recent&country=ke&employment_type=full_time&remote_type=remote&seniority=senior&category=data'
    );
  });

  it('is empty when no island param is present (utm noise shares the page-1 entry)', () => {
    expect(islandSearch(new URL('https://x/jobs/?utm_campaign=launch&r=0.123'))).toBe('');
    expect(islandSearch(new URL('https://x/jobs/'))).toBe('');
    expect(islandSearch(new URL('https://x/jobs/?q=%20%20'))).toBe('');
  });

  it('normalises page: dropped without a cursor, clamped with one', () => {
    expect(islandSearch(new URL('https://x/jobs/?page=7'))).toBe('');
    expect(islandSearch(new URL('https://x/jobs/?cursor=c&page=99999999999'))).toBe('?cursor=c&page=500');
    expect(islandSearch(new URL('https://x/jobs/?cursor=c&page=-3'))).toBe('?cursor=c&page=2');
    expect(islandSearch(new URL('https://x/jobs/?cursor=c&page=abc'))).toBe('?cursor=c&page=2');
  });
});

describe('category slug from path', () => {
  it.each([
    ['/categories/education/', 'education'],
    ['/categories/Media_Production', 'media_production'],
    ['/categories/customer-support/', 'customer-support'],
  ])('%s -> %s', (path, slug) => expect(categorySlugFromPath(path)).toBe(slug));

  it.each(['/categories/%E0%A4%A/', '/categories/a%3Cb/', '/categories/%20x/', `/categories/${'a'.repeat(65)}/`])(
    'rejects %s',
    (path) => expect(categorySlugFromPath(path)).toBeNull()
  );

  it('has no slug on other paths', () => {
    expect(categorySlugFromPath('/categories/')).toBeUndefined();
    expect(categorySlugFromPath('/categories/a/b/')).toBeUndefined();
  });
});

describe('stylesheet preload header', () => {
  it('preloads the shell\'s versioned stylesheet', () => {
    expect(stylesheetPreload('<head><link rel="stylesheet" href="/css/main.css?v=abc123"></head>')).toBe(
      '</css/main.css?v=abc123>; rel=preload; as=style'
    );
    expect(stylesheetPreload('<link rel=stylesheet href=/css/main.css?v=1>')).toBe('</css/main.css?v=1>; rel=preload; as=style');
  });
  it('sends nothing without a same-origin stylesheet', () => {
    expect(stylesheetPreload('<head></head>')).toBe('');
    expect(stylesheetPreload('<link rel="stylesheet" href="https://cdn.example/x.css">')).toBe('');
  });
});

describe('isListVariant', () => {
  const v = (s: string) => isListVariant(new URL(`https://stawicv.com/jobs/${s}`));
  it('the clean list URL, and tracking params, are not variants', () => {
    expect(v('')).toBe(false);
    expect(v('?utm_source=whatsapp&utm_medium=share&fbclid=x&gclid=y&ref=tg')).toBe(false);
  });
  it('search, filters, paging and kind are variants (noindex, follow)', () => {
    for (const q of ['?q=nurse', '?page=2', '?cursor=abc', '?kind=tender', '?remote=1', '?utm_source=x&l=nairobi']) {
      expect(v(q)).toBe(true);
    }
  });
  it('a param that picks a distinct canonical list is not a variant on its own', () => {
    const c = (s: string) => isListVariant(new URL(`https://stawicv.com/categories/nursing/${s}`), ['kind']);
    expect(c('?kind=scholarship')).toBe(false);
    expect(c('?kind=scholarship&page=2')).toBe(true);
    expect(c('?q=nurse')).toBe(true);
  });
});

describe('visitor country in the list cache key', () => {
  const req = (country?: string) =>
    new Request('https://x/jobs/', country === undefined ? {} : { headers: { 'CF-IPCountry': country } });

  it('takes any country from CF-IPCountry; an unknown one shares the plain order', () => {
    expect(visitorNear(req('KE'))).toBe('KE');
    expect(visitorNear(req('ng'))).toBe('NG');
    expect(visitorNear(req('US'))).toBe('US');
    expect(visitorNear(req('de'))).toBe('DE');
    expect(visitorNear(req('EU'))).toBe('');
    expect(visitorNear(req('XX'))).toBe('');
    expect(visitorNear(req('T1'))).toBe('');
    expect(visitorNear(req(''))).toBe('');
    expect(visitorNear(req())).toBe('');
  });

  it('keys a page by the bucket only when its first request is ordered by it', () => {
    expect(nearCacheKey({ kind: 'job', sort: 'recent', limit: '25', near: 'KE' })).toBe('&__near=KE');
    expect(nearCacheKey({ kind: 'job', sort: 'recent', limit: '25' })).toBe('');
    expect(nearCacheKey({ kind: 'job', category: 'data', sort: 'recent', limit: '25' })).toBe('');
    expect(nearCacheKey(undefined)).toBe('');
  });
});

describe('visitor-ordered pages are never shared by a URL-keyed cache', () => {
  const page = () =>
    new Response('<html></html>', {
      headers: { 'Cache-Control': 'public, max-age=60, s-maxage=120, stale-while-revalidate=600', 'X-Test': '1' },
    });

  it('serves a page ordered by the visitor country as private', async () => {
    const out = forVisitor(page(), '&__near=KE');
    expect(out.headers.get('Cache-Control')).toBe('private, max-age=60, stale-while-revalidate=600');
    expect(out.headers.get('Cache-Control')).not.toContain('s-maxage');
    expect(out.headers.get('X-Test')).toBe('1');
    expect(await out.text()).toBe('<html></html>');
  });

  it('keys the default listing by country, the plain order included', () => {
    expect(visitorCacheKey(true, 'KE')).toBe('&__near=KE');
    expect(visitorCacheKey(true, '')).toBe('&__near=-');
    expect(visitorCacheKey(false, '')).toBe('');
    expect(visitorCacheKey(false, 'KE')).toBe('');
    // The plain default page differs from what a visitor from a known country
    // sees at the same URL, so it goes out private as well.
    expect(forVisitor(page(), visitorCacheKey(true, '')).headers.get('Cache-Control')).toMatch(/^private/);
  });

  it('leaves every other page public', () => {
    const res = page();
    expect(forVisitor(res, '')).toBe(res);
    expect(forVisitor(page(), '').headers.get('Cache-Control')).toContain('s-maxage=120');
  });
});
