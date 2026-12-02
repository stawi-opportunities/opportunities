import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  BudgetExceeded,
  chunkEntries,
  chunkTotal,
  type StartStore,
} from '../../../functions/_lib/sitemap';
// @ts-ignore -- plain ESM fixture module (opaque base64 cursors, 2 per page)
import { JOBS, OTHER_KINDS, route } from '../fixtures/data.mjs';

// The discovery API is the fixture backend (it rejects anything but its own
// opaque cursors); fetch is the Worker's boundary to it.
const env = { JOBS_API_URL: 'https://api.test/opportunities', SITEMAP_PAGES_PER_CHUNK: '1' } as never;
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
  it('counts chunks from total, the page size the API served and pages per chunk', async () => {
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

  it('remembers chunk starts, so a later chunk costs one page', async () => {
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
    // 9 listings, 2 per page: page 5 holds the last one (funding).
    expect(out.map((e) => e.path)).toEqual([`/funding/${OTHER_KINDS[3].slug}/`]);
  });

  it('past the end is empty, not an error', async () => {
    expect(await chunkEntries(env, 99, memStore(), 50)).toEqual([]);
  });
});

describe('sources that forbid redistribution', () => {
  it('leave their listings out of the sitemap chunks (Himalayas terms); other listings stay', async () => {
    vi.stubGlobal('fetch', async () =>
      new Response(
        JSON.stringify({
          total: 4,
          has_more: false,
          results: [
            { slug: 'kept-1', kind: 'job', posted_at: '2026-11-30T00:00:00Z', apply_url: 'https://boards.greenhouse.io/x/1' },
            { slug: 'himalayas-1', kind: 'job', apply_url: 'https://himalayas.app/companies/acme/jobs/dev?utm_source=api' },
            // Flagged by the API from the source's stamp, whatever the apply URL.
            {
              slug: 'himalayas-2',
              kind: 'job',
              apply_url: 'https://careers.acme.example/jobs/dev',
              redistribution_forbidden: true,
            },
            { slug: 'kept-2', kind: 'job', apply_url: 'https://nothimalayas.app/jobs/2' },
          ],
        }),
        { status: 200 }
      )
    );
    const store: StartStore = { get: async () => undefined, put: async () => undefined };
    const paths = (await chunkEntries(env, 1, store)).map((e) => e.path);
    expect(paths).toEqual(['/jobs/kept-1/', '/jobs/kept-2/']);
  });
});
