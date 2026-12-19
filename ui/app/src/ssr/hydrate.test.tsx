import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act } from '@testing-library/react';

// The auth runtime is the boundary to @stawi/auth-runtime (an external
// package). A returning, signed-in visitor is the hard case: the browser
// knows more than the server did, and the first render must still match.
let authState = 'authenticated';
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => authState,
    onAuthStateChange: () => () => undefined,
    getClaims: () => Promise.resolve({}),
    prefetchDiscovery: () => Promise.resolve(),
  }),
}));
vi.mock('@/analytics/posthog', () => ({ initPostHog: vi.fn(), setAnalyticsUser: vi.fn() }));

import { renderListing } from './render';
import { HYDRATION_MISMATCH, mountIsland } from './mount';
import ListingIsland from '@/components/listing/ListingBrowser';

const row = (n: number) => ({
  id: `j${n}`,
  slug: `job-${n}-at-acme-0000000${n}`,
  title: `Job title ${n}`,
  company: 'Acme',
  kind: 'job',
  location_text: 'Nairobi, Kenya',
  country: 'KE',
  posted_at: new Date(Date.now() - n * 86_400_000).toISOString(),
  deadline: '',
});
const page = {
  query: '',
  results: [row(1), row(2), row(3)],
  total: 3,
  facets: { country: [{ key: 'KE', count: 3 }] },
};

/** Puts the page the Pages Function serves into the document. */
function serve(
  env: { pathname: string; search: string; dataset: Record<string, string> },
  data = page
) {
  const { html, state } = renderListing(env, [data]);
  const mount = document.createElement('div');
  mount.id = 'mount-listing';
  for (const [k, v] of Object.entries(env.dataset)) mount.dataset[k] = v;
  mount.innerHTML = html;
  document.body.append(mount);
  const script = document.createElement('script');
  script.type = 'application/json';
  script.id = 'ssr-state-mount-listing';
  script.textContent = JSON.stringify(state);
  document.body.append(script);
  window.history.replaceState({}, '', env.pathname + env.search);
  return mount;
}

describe('list islands hydrate the server markup', () => {
  let errors: unknown[][];
  beforeEach(() => {
    errors = [];
    vi.spyOn(console, 'error').mockImplementation((...a: unknown[]) => void errors.push(a));
    localStorage.clear();
    // jsdom has no matchMedia (ThemeProvider reads the colour scheme).
    window.matchMedia ??= ((q: string) => ({
      matches: false,
      media: q,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
    })) as unknown as typeof window.matchMedia;
  });
  afterEach(() => {
    document.body.innerHTML = '';
    vi.restoreAllMocks();
  });

  it.each([
    ['a signed-out visitor', 'unauthenticated', false],
    ['a returning signed-in visitor', 'authenticated', true],
  ])('%s: no mismatch, and the rows on screen are kept, not re-created', async (_, state, hint) => {
    authState = state;
    if (hint) localStorage.setItem('stawi.authed', '1');
    const mount = serve({ pathname: '/jobs/', search: '', dataset: { kind: 'job' } });
    const firstRow = mount.querySelector('a[href="/jobs/job-1-at-acme-00000001/"]');
    expect(firstRow).not.toBeNull();

    await act(async () => {
      mountIsland(mount, ListingIsland as never, 'mount-listing');
    });

    expect(mount.hasAttribute('data-island-ready')).toBe(true);
    // Same node: hydration adopted it. createRoot would have replaced it.
    expect(mount.querySelector('a[href="/jobs/job-1-at-acme-00000001/"]')).toBe(firstRow);
    expect(errors.map((e) => String(e[0]))).toEqual([]);
  });

  it("redraws each row's date for the reader's own day, without a mismatch", async () => {
    authState = 'unauthenticated';
    vi.useFakeTimers({ toFake: ['Date'] });
    try {
      // 20:00 on 26 December in New York is already the 27th on the server.
      vi.setSystemTime('2026-12-27T01:00:00Z');
      vi.stubEnv('TZ', 'UTC');
      const dated = { ...page, results: [{ ...row(1), deadline: '2026-12-27T00:00:00Z' }] };
      const mount = serve({ pathname: '/jobs/', search: '', dataset: { kind: 'job' } }, dated);
      const link = mount.querySelector('a[href^="/jobs/job-1-"]');
      expect(link?.textContent).toContain('Closes today');

      vi.stubEnv('TZ', 'America/New_York');
      await act(async () => {
        mountIsland(mount, ListingIsland as never, 'mount-listing');
      });
      expect(link?.textContent).toContain('1 day left');
      expect(link?.textContent).not.toContain('Closes today');
      expect(mount.querySelector('a[href^="/jobs/job-1-"]')).toBe(link);
      expect(errors.map((e) => String(e[0]))).toEqual([]);
    } finally {
      vi.useRealTimers();
      vi.unstubAllEnvs();
    }
  });

  it('a filtered list (query string, country page) hydrates too', async () => {
    authState = 'unauthenticated';
    const mount = serve({
      pathname: '/l/ke/',
      search: '?remote=remote',
      dataset: { kind: 'job', country: 'KE' },
    });
    await act(async () => {
      mountIsland(mount, ListingIsland as never, 'mount-listing');
    });
    expect(mount.hasAttribute('data-island-ready')).toBe(true);
    expect(errors.map((e) => String(e[0]))).toEqual([]);
  });

  it('reports a mismatch instead of hiding it', async () => {
    authState = 'unauthenticated';
    const mount = serve({ pathname: '/jobs/', search: '', dataset: { kind: 'job' } });
    // Markup that is not what the island renders.
    mount.querySelector('h2, p, span')!.textContent = 'tampered';
    await act(async () => {
      mountIsland(mount, ListingIsland as never, 'mount-listing');
    });
    expect(errors.some((e) => e[0] === HYDRATION_MISMATCH || /hydrat/i.test(String(e[0])))).toBe(
      true
    );
  });

  it('a static shell (no server state) still renders from scratch', async () => {
    authState = 'unauthenticated';
    const mount = document.createElement('div');
    mount.id = 'mount-listing';
    mount.dataset.kind = 'job';
    mount.innerHTML = '<div class="skeleton">placeholder</div>';
    document.body.append(mount);
    await act(async () => {
      mountIsland(mount, ListingIsland as never, 'mount-listing');
    });
    expect(mount.querySelector('.skeleton')?.textContent).not.toBe('placeholder');
    expect(errors.filter((e) => e[0] === HYDRATION_MISMATCH)).toEqual([]);
  });
});
