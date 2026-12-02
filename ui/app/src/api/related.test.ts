import { afterEach, describe, expect, it, vi } from 'vitest';
import { decodeEntities, fetchRelated, splitRelated } from './related';

// fetch is the browser boundary to the discovery API; stub it to see the URL.
afterEach(() => vi.unstubAllGlobals());

const row = (slug: string) => ({ slug }) as never;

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
    expect(out).toEqual({ similar: [{ slug: 'b' }], sameCompany: [], companyName: '' });
  });

  it('treats an API error as "no related jobs"', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('nope', { status: 404 })));
    await expect(fetchRelated('x')).resolves.toEqual({
      similar: [],
      sameCompany: [],
      companyName: '',
    });
  });
});

describe('splitRelated', () => {
  it("reads main's shape: same_company is { name, results }", () => {
    expect(
      splitRelated(
        {
          source_slug: 'me',
          similar: [row('a'), row('b')],
          same_company: { name: 'AT&amp;T', results: [row('c')] },
          results: [row('a'), row('b')],
        },
        'me'
      )
    ).toEqual({ similar: [row('a'), row('b')], sameCompany: [row('c')], companyName: 'AT&T' });
  });

  it('a placeholder employer (name null) keeps its rows but names nobody', () => {
    expect(
      splitRelated({ source_slug: 'me', same_company: { name: null, results: [row('c')] } }, 'me')
    ).toMatchObject({ sameCompany: [row('c')], companyName: '' });
  });

  it('still accepts the early bare-array same_company', () => {
    expect(splitRelated({ source_slug: 'me', same_company: [row('c')] }, 'me')).toMatchObject({
      sameCompany: [row('c')],
    });
  });

  it('falls back to results when the API has not split them yet', () => {
    expect(splitRelated({ source_slug: 'me', results: [row('a')] }, 'me')).toEqual({
      similar: [row('a')],
      sameCompany: [],
      companyName: '',
    });
  });

  it('never lists the page itself, and a job in both lists shows once', () => {
    expect(
      splitRelated(
        {
          source_slug: 'me',
          similar: [row('me'), row('a'), row('c')],
          same_company: { name: 'Acme', results: [row('c'), row('me')] },
        },
        'me'
      )
    ).toEqual({ similar: [row('a')], sameCompany: [row('c')], companyName: 'Acme' });
  });

  it('tolerates junk', () => {
    expect(
      splitRelated({ source_slug: 'me', similar: 'x' as never, same_company: null as never }, 'me')
    ).toEqual({
      similar: [],
      sameCompany: [],
      companyName: '',
    });
    expect(splitRelated(null, 'me')).toEqual({ similar: [], sameCompany: [], companyName: '' });
  });
});

describe('related rails', () => {
  it('decode HTML entities in titles and names', () => {
    expect(decodeEntities('AT&amp;T &#38; Sons &#x27;Ltd&#x27; &lt;b&gt; &bogus;')).toBe(
      "AT&T & Sons 'Ltd' <b> &bogus;"
    );
    const out = splitRelated(
      {
        source_slug: 'me',
        similar: [{ slug: 'a', title: 'Q&amp;A Lead', company: 'AT&amp;T' } as never],
      },
      'me'
    );
    expect(out.similar[0]).toMatchObject({ title: 'Q&A Lead', company: 'AT&T' });
  });

  it('give up after the timeout instead of hanging', async () => {
    vi.useFakeTimers();
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_u: string, init: RequestInit) =>
          new Promise((_, reject) =>
            init.signal?.addEventListener('abort', () =>
              reject(new DOMException('timed out', 'TimeoutError'))
            )
          )
      )
    );
    const p = fetchRelated('slow');
    await vi.advanceTimersByTimeAsync(6100);
    await expect(p).resolves.toEqual({ similar: [], sameCompany: [], companyName: '' });
    vi.useRealTimers();
  });
});
