import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  BudgetExceeded,
  chunkEntries,
  chunkTotal,
  type StartStore,
} from '../../../functions/_lib/sitemap';
// @ts-ignore -- plain ESM fixture module (opaque base64 cursors, 2 per page)
import { JOBS, OTHER_KINDS, route } from '../fixtures/data.mjs';

// The discovery API is the fixture backend, including the #241 sitemap feed
// (it rejects anything but its own opaque cursors); fetch is the Worker's
// boundary to it. Chunks are 2 URLs here.
const env = { JOBS_API_URL: 'https://api.test/opportunities', SITEMAP_FEED_LIMIT: '2' } as never;
let calls = 0;

beforeEach(() => {
  calls = 0;
  vi.stubGlobal('fetch', async (input: string) => {
    calls++;
    const u = new URL(input);
    const { status, body } = route(u.pathname, u.searchParams);
    return new Response(JSON.stringify(body), { status });
  });
});
afterEach(() => vi.unstubAllGlobals());

function memStore(): StartStore & { data: Map<number, string> } {
  const data = new Map<number, string>();
  return { data, get: async (n) => data.get(n), put: async (n, c) => void data.set(n, c) };
}

const ALL = [...JOBS, ...OTHER_KINDS];

describe('listing sitemap chunks over opaque cursors', () => {
  it('counts chunks from the feed total and the feed page size', async () => {
    expect(await chunkTotal(env)).toBe(Math.ceil(ALL.length / 2));
  });

  it('chunks cover every listing once, in order, each under its own type prefix', async () => {
    const store = memStore();
    const n = await chunkTotal(env);
    const paths: string[] = [];
    for (let i = 1; i <= n; i++) paths.push(...(await chunkEntries(env, i, store)).map((e) => e.path));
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
    expect(out.map((e) => e.path)).toEqual([`/funding/${OTHER_KINDS[3].slug}/`]);
  });

  it('past the end is empty, not an error', async () => {
    expect(await chunkEntries(env, 99, memStore(), 50)).toEqual([]);
  });
});

describe('sitemap feed contract', () => {
  it('uses only the bulk feed, never the search walk', async () => {
    const seen: string[] = [];
    vi.stubGlobal('fetch', async (input: string) => {
      const u = new URL(input);
      seen.push(u.pathname);
      const { status, body } = route(u.pathname, u.searchParams);
      return new Response(JSON.stringify(body), { status });
    });
    const store = memStore();
    await chunkTotal(env);
    await chunkEntries(env, 3, store);
    expect(new Set(seen)).toEqual(new Set(['/opportunities/api/sitemap/opportunities']));
  });
});
