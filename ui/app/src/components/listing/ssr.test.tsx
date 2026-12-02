// @vitest-environment node
// The list islands must render under react-dom/server (SSR list pages,
// #243): no window/document at render time, same markup as the client.
import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ListingIsland, { ListingBrowser } from './ListingBrowser';
import { JobRow } from '@/components/JobRow';
import HomeCountries from '@/components/HomeCountries';
import CategoryDirectory from '@/components/CategoryDirectory';
import { I18nProvider } from '@/i18n/I18nProvider';
import type { SearchResult } from '@/types/search';

function withQuery(ui: React.ReactElement, seed?: (qc: QueryClient) => void) {
  const qc = new QueryClient();
  seed?.(qc);
  return renderToString(
    <QueryClientProvider client={qc}>
      <I18nProvider>{ui}</I18nProvider>
    </QueryClientProvider>
  );
}

const row: SearchResult = {
  id: '1',
  slug: 'data-analyst-1',
  title: 'DATA ANALYST',
  apply_url: '',
  company: 'Safaricom',
  location_text: 'Nairobi, KE',
  country: 'KE',
  remote_type: '',
  category: '',
  kind: 'job',
  salary_min: 0,
  salary_max: 0,
  currency: '',
  posted_at: '2026-11-27T09:00:00Z',
  deadline: '2026-12-27T09:00:00Z',
  quality_score: 0,
  snippet: '',
  is_featured: false,
};

describe('islands under react-dom/server', () => {
  it('has no browser globals in this environment', () => {
    expect(typeof window).toBe('undefined');
  });

  it('ListingBrowser renders its first state server-side', () => {
    const html = withQuery(<ListingBrowser kind="job" fixed={{ country: 'KE' }} />);
    expect(html).toContain('role="search"');
    expect(html).toContain('Loading jobs');
  });

  it('ListingBrowser renders results seeded into the cache (what SSR fetches)', () => {
    const html = withQuery(<ListingBrowser kind="job" />, (qc) =>
      qc.setQueryData(['search', { kind: 'job', sort: 'recent', limit: 25 }], {
        query: '',
        results: [row],
        total: 1,
        has_more: false,
        cursor_next: '',
        facets: { category: [], remote_type: [], employment_type: [], seniority: [], country: [] },
        sort: 'recent',
      })
    );
    expect(html).toContain('Data Analyst');
    expect(html).toContain('1 job');
  });

  it('renders pagination links server-side from the island path', () => {
    const html = withQuery(<ListingBrowser kind="job" pathname="/jobs/" />, (qc) =>
      qc.setQueryData(['search', { kind: 'job', sort: 'recent', limit: 25 }], {
        query: '',
        results: [row],
        total: 60,
        limit: 25,
        has_more: true,
        cursor_next: 'k2',
        facets: { category: [], remote_type: [], employment_type: [], seniority: [], country: [] },
        sort: 'recent',
      })
    );
    expect(html).toContain('href="/jobs/?cursor=k2&amp;page=2"');
  });

  it('the island entry, rows, home panels and the category directory render too', () => {
    expect(() => withQuery(<ListingIsland />)).not.toThrow();
    expect(
      withQuery(
        <ul>
          <JobRow result={row} now={Date.parse('2026-11-29T09:00:00Z')} />
        </ul>
      )
    ).toContain('28 days left');
    expect(() => withQuery(<HomeCountries />)).not.toThrow();
    expect(() => withQuery(<CategoryDirectory />)).not.toThrow();
  });

  it('a row for a listing with no employer shows the title letter, not "?"', () => {
    const html = renderToString(
      <JobRow
        result={{ ...row, title: 'Watchman', company: '' }}
        now={Date.parse('2026-11-29T09:00:00Z')}
      />
    );
    expect(html).toContain('>W</span>');
    expect(html).not.toContain('>?</span>');
  });
});
