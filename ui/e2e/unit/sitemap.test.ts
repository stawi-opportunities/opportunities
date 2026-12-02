import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  BudgetExceeded,
  chunkEntries,
  chunkTotal,
  EmptyFeed,
  pageLinks,
  type StartStore,
} from '../../../functions/_lib/sitemap';
import { onRequestGet as indexGet } from '../../../functions/sitemap.xml';
import { onRequestGet as chunkGet } from '../../../functions/sitemaps/jobs/[page]';
// @ts-ignore -- plain ESM fixture module (opaque base64 cursors)
import { JOBS, NO_REDISTRIBUTION_LISTING, OTHER_KINDS, route } from '../fixtures/data.mjs';

// The discovery API is the fixture backend, including the sitemap feed (it
// rejects anything but its own opaque cursors); fetch is the Worker's
// boundary to it. Chunks are 2 URLs here.
const env = { JOBS_API_URL: 'https://api.test/opportunities', SITEMAP_FEED_LIMIT: '2' } as never;
let calls = 0;
let seen: string[] = [];

function fixtureFetch(input: string) {
  calls++;
  const u = new URL(input);
  seen.push(u.pathname);
  const { status, body } = route(u.pathname, u.searchParams);
  return new Response(JSON.stringify(body), { status });
}

beforeEach(() => {
  calls = 0;
  seen = [];
  vi.stubGlobal('fetch', async (input: string) => fixtureFetch(input));
});
afterEach(() => vi.unstubAllGlobals());

function memStore(): StartStore & { data: Map<number, string> } {
  const data = new Map<number, string>();
  return { data, get: async (n) => data.get(n), put: async (n, c) => void data.set(n, c) };
}

function stubFeed(handler: (u: URL) => Response) {
  vi.stubGlobal('fetch', async (input: string) => {
    calls++;
    return handler(new URL(input));
  });
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const ALL = [...JOBS, ...OTHER_KINDS];

describe('listing sitemap chunks over opaque cursors', () => {
  it('counts chunks from the feed total and the feed page size', async () => {
    expect(await chunkTotal(env)).toBe(Math.ceil(ALL.length / 2));
  });

  it('chunks cover every listing once, in order, each under its own type prefix', async () => {
    const store = memStore();
    const n = await chunkTotal(env);
    const paths: string[] = [];
    for (let i = 1; i <= n; i++) paths.push(...((await chunkEntries(env, i, store)) ?? []).map((e) => e.path));
    expect(paths).toHaveLength(ALL.length);
    expect(new Set(paths).size).toBe(ALL.length);
    expect(paths).toContain(`/scholarships/${OTHER_KINDS[0].slug}/`);
    expect(paths[0]).toBe(`/jobs/${JOBS[0].slug}/`);
  });

  it('remembers chunk starts, so a later chunk costs one feed call', async () => {
    const store = memStore();
    await chunkEntries(env, 1, store);
    await chunkEntries(env, 2, store);
    calls = 0;
    await chunkEntries(env, 3, store);
    expect(calls).toBe(1);
  });

  it('over budget: fails, keeps its progress, and the retry gets further', async () => {
    const store = memStore();
    await expect(chunkEntries(env, 5, store, 2)).rejects.toBeInstanceOf(BudgetExceeded);
    expect(store.data.has(3)).toBe(true);
    const out = await chunkEntries(env, 5, store, 3);
    // 9 listings, 2 per chunk: chunk 5 holds the last one (funding).
    expect(out?.map((e) => e.path)).toEqual([`/funding/${OTHER_KINDS[3].slug}/`]);
  });

  it('past the end is null (not found), not an error', async () => {
    expect(await chunkEntries(env, 99, memStore(), 50)).toBeNull();
  });

  it('uses only the bulk feed, never the search walk', async () => {
    const store = memStore();
    await chunkTotal(env);
    await chunkEntries(env, 3, store);
    expect(new Set(seen)).toEqual(new Set(['/opportunities/api/sitemap/opportunities']));
  });
});

describe('sources that forbid redistribution', () => {
  it('never reach a chunk: the feed leaves them out and nothing adds them back', async () => {
    const store = memStore();
    const n = await chunkTotal(env);
    const paths: string[] = [];
    for (let i = 1; i <= n; i++) paths.push(...((await chunkEntries(env, i, store)) ?? []).map((e) => e.path));
    expect(paths.length).toBeGreaterThan(0);
    expect(paths.some((p) => p.includes(NO_REDISTRIBUTION_LISTING.slug))).toBe(false);
    expect(n).toBe(Math.ceil(ALL.length / 2)); // and they are not counted
  });
});

describe('feed answers the walk cannot trust', () => {
  it.each([400, 404, 500, 503])('a %i on the total is an error, not a size', async (status) => {
    stubFeed(() => json({ error: 'x' }, status));
    await expect(chunkTotal(env)).rejects.toThrow(`HTTP ${status}`);
  });

  it.each([400, 404, 500, 503])('a %i on a page is an error, and no start is stored', async (status) => {
    stubFeed(() => json({ error: 'x' }, status));
    const store = memStore();
    await expect(chunkEntries(env, 2, store)).rejects.toThrow(`HTTP ${status}`);
    expect(store.data.size).toBe(0);
  });

  it('a 200 with total 0 or no total is EmptyFeed, so no index is cached on it', async () => {
    stubFeed(() => json({ items: [], total: 0, has_more: false }));
    await expect(chunkTotal(env)).rejects.toBeInstanceOf(EmptyFeed);
    stubFeed(() => json({ items: [], has_more: false }));
    await expect(chunkTotal(env)).rejects.toBeInstanceOf(EmptyFeed);
  });

  it('sizes chunks by the cap the API reports when it is below the asked limit', async () => {
    const big = { JOBS_API_URL: 'https://api.test/opportunities' } as never; // asks 5000
    stubFeed(() => json({ items: [], total: 12_000, has_more: true, limit: 1, max_limit: 2000 }));
    expect(await chunkTotal(big)).toBe(6);
    stubFeed(() => json({ items: [], total: 12_000, has_more: true, limit: 1 })); // older API: 10000 cap
    expect(await chunkTotal(big)).toBe(3);
  });

  it('a short page with has_more still chains: the next chunk starts at its cursor', async () => {
    // Page 1 is short (1 of 2); page 2 is full; page 3 ends the feed.
    const pages: Record<string, unknown> = {
      '': { items: [{ slug: 'a', kind: 'job' }], has_more: true, cursor_next: 'c2', total: 4 },
      c2: { items: [{ slug: 'b', kind: 'job' }, { slug: 'c', kind: 'job' }], has_more: true, cursor_next: 'c3' },
      c3: { items: [{ slug: 'd', kind: 'job' }], has_more: false, cursor_next: '' },
    };
    stubFeed((u) => json(pages[u.searchParams.get('cursor') ?? '']));
    const store = memStore();
    const paths: string[] = [];
    for (let i = 1; i <= 3; i++) paths.push(...((await chunkEntries(env, i, store)) ?? []).map((e) => e.path));
    expect(paths).toEqual(['/jobs/a/', '/jobs/b/', '/jobs/c/', '/jobs/d/']);
    expect(await chunkEntries(env, 4, store)).toBeNull();
  });
});

describe('crossing a page without parsing its items', () => {
  it('reads has_more and cursor_next after the items, in the API field order', () => {
    const text = JSON.stringify({
      items: [{ slug: 'x', kind: 'job', lastmod: '2026-11-30' }],
      total: 9,
      has_more: true,
      cursor_next: 'bzE6Yw',
      limit: 2,
      max_limit: 10000,
    });
    expect(pageLinks(text)).toMatchObject({ has_more: true, cursor_next: 'bzE6Yw' });
  });

  it('is not fooled by "has_more" inside an item string', () => {
    const text = JSON.stringify({
      items: [{ slug: 'a-"has_more":false-b', kind: 'job' }],
      has_more: true,
      cursor_next: 'c2',
    });
    expect(pageLinks(text)).toMatchObject({ has_more: true, cursor_next: 'c2' });
  });

  it('still reads the links when the fields come before the items', () => {
    const text = JSON.stringify({ has_more: true, cursor_next: 'c2', items: [{ slug: 'x' }] });
    expect(pageLinks(text)).toMatchObject({ has_more: true, cursor_next: 'c2' });
  });
});

// The Pages handlers, over an in-memory edge cache.
function memCache() {
  const m = new Map<string, Response>();
  return {
    keys: () => [...m.keys()],
    match: async (r: Request) => m.get(r.url)?.clone(),
    put: async (r: Request, res: Response) => void m.set(r.url, res.clone()),
  };
}

function ctx(path: string, params: Record<string, string> = {}) {
  const waits: Promise<unknown>[] = [];
  return {
    waits,
    c: {
      request: new Request(`https://stawicv.com${path}`),
      env,
      params,
      waitUntil: (p: Promise<unknown>) => void waits.push(p),
    } as never,
  };
}

describe('sitemap handlers', () => {
  let cache: ReturnType<typeof memCache>;
  beforeEach(() => {
    cache = memCache();
    vi.stubGlobal('caches', { default: cache });
  });

  it('caches a sized index', async () => {
    const { c, waits } = ctx('/sitemap.xml');
    const res = await indexGet(c);
    await Promise.all(waits);
    expect(res.headers.get('Cache-Control')).toContain('max-age=3600');
    expect((await res.text()).match(/\/sitemaps\/jobs\/\d+\.xml/g)).toHaveLength(Math.ceil(ALL.length / 2));
    expect(cache.keys()).toHaveLength(1);
  });

  it.each([
    ['a 5xx', () => json({ error: 'x' }, 503)],
    ['a 200 with total 0', () => json({ items: [], total: 0, has_more: false })],
  ])('after %s serves a 1-chunk index uncached', async (_name, answer) => {
    stubFeed(answer);
    const { c, waits } = ctx('/sitemap.xml');
    const res = await indexGet(c);
    await Promise.all(waits);
    expect(res.status).toBe(200);
    expect(res.headers.get('Cache-Control')).toBe('no-store');
    expect((await res.text()).match(/\/sitemaps\/jobs\/\d+\.xml/g)).toHaveLength(1);
    expect(cache.keys()).toHaveLength(0);
  });

  it('a chunk past the total is 404 after one cheap call, with no walk', async () => {
    const { c } = ctx('/sitemaps/jobs/99999.xml', { page: '99999.xml' });
    const res = await chunkGet(c);
    expect(res.status).toBe(404);
    expect(calls).toBe(1);
  });

  it('a feed error on a chunk is 503 with Retry-After and nothing cached', async () => {
    stubFeed(() => json({ error: 'x' }, 500));
    const { c, waits } = ctx('/sitemaps/jobs/1.xml', { page: '1.xml' });
    const res = await chunkGet(c);
    await Promise.all(waits);
    expect(res.status).toBe(503);
    expect(res.headers.get('Retry-After')).toBe('300');
    expect(cache.keys()).toHaveLength(0);
  });

  it('serves and caches a chunk', async () => {
    const { c, waits } = ctx('/sitemaps/jobs/1.xml', { page: '1.xml' });
    const res = await chunkGet(c);
    await Promise.all(waits);
    expect(res.status).toBe(200);
    expect(await res.text()).toContain(`/jobs/${JOBS[0].slug}/`);
    expect(cache.keys().some((k) => k.includes('/sitemaps/jobs/1.xml'))).toBe(true);
  });
});
