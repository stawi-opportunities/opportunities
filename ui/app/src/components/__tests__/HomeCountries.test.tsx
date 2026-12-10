// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import HomeCountries from '@/components/HomeCountries';

function render(facet?: { key: string; count: number }[], total = 0) {
  const qc = new QueryClient();
  if (facet)
    qc.setQueryData(['home-countries'], { total, results: [], facets: { country: facet } });
  return renderToString(
    <QueryClientProvider client={qc}>
      <HomeCountries />
    </QueryClientProvider>
  );
}

const names = (html: string) => [...html.matchAll(/href="\/l\/(\w\w)\/"/g)].map((m) => m[1]);

describe('home countries strip', () => {
  it('keeps the African hubs, in the server order, whatever the global counts', () => {
    const html = render(
      [
        { key: 'NG', count: 7209 },
        { key: 'US', count: 7148 },
        { key: 'ZA', count: 6166 },
        { key: 'DE', count: 4019 },
        { key: 'KE', count: 3343 },
        { key: 'UG', count: 275 },
        { key: 'GH', count: 158 },
      ],
      48000
    );
    expect(names(html)).toEqual(['ke', 'ng', 'za', 'ug', 'gh']);
    expect(html).not.toContain('United States');
    expect(html).toContain('3,343');
    expect(html).toContain('158');
    expect(html).toContain('48,000 open jobs');
  });

  it('before the counts load, renders what the server page shows', () => {
    const html = render();
    expect(names(html)).toEqual(['ke', 'ng', 'za', 'ug', 'gh']);
    expect(html.match(/Explore/g)).toHaveLength(5);
  });

  it('sums code and name spellings; a hub with no jobs says Explore with no bar', () => {
    const html = render([
      { key: 'KE', count: 100 },
      { key: 'ke', count: 5 },
      { key: 'Kenya', count: 10 },
      { key: 'NG', count: 50 },
    ]);
    expect(html).toContain('>115<');
    expect(html.match(/Explore/g)).toHaveLength(3);
    expect(html.match(/width:0%/g)).toHaveLength(3);
  });
});
