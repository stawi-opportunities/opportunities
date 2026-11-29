import { afterEach, describe, expect, it, vi } from 'vitest';
import { fetchRelated } from './related';

// fetch is the browser boundary to the discovery API; stub it to see the URL.
afterEach(() => vi.unstubAllGlobals());

describe('fetchRelated', () => {
  it('calls the discovery API origin, not the site origin', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ source_slug: 'a', count: 1, results: [{ slug: 'b' }] }), {
        status: 200,
      })
    );
    vi.stubGlobal('fetch', fetchMock);
    const out = await fetchRelated('qa-engineer-1', 4);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String(fetchMock.mock.calls[0]![0])).toBe(
      'https://api.stawi.org/opportunities/api/opportunities/qa-engineer-1/related?limit=4'
    );
    expect(out).toEqual([{ slug: 'b' }]);
  });

  it('treats an API error as "no related jobs"', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('nope', { status: 404 })));
    await expect(fetchRelated('x')).resolves.toEqual([]);
  });
});
