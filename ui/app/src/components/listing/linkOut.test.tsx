// @vitest-environment node
// The link-out to other job boards on list pages: server-rendered with the
// list (same markup the island hydrates), only for jobs, only when few.
import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { FEW_RESULTS, ListingBrowser } from './ListingBrowser';
import { I18nProvider } from '@/i18n/I18nProvider';
import type { SearchResult } from '@/types/search';

const row = (i: number): SearchResult => ({
  id: String(i),
  slug: `driver-${i}`,
  title: 'Driver',
  apply_url: '',
  company: 'Acme',
  location_text: 'Nairobi, KE',
  country: 'KE',
  remote_type: '',
  category: '',
  kind: 'job',
  salary_min: 0,
  salary_max: 0,
  currency: '',
  posted_at: '2026-11-27T09:00:00Z',
  deadline: '',
  quality_score: 0,
  snippet: '',
  is_featured: false,
});

function renderList(kind: string, search: string, key: Record<string, unknown>, n: number) {
  const qc = new QueryClient();
  qc.setQueryData(['search', key], {
    query: '',
    results: Array.from({ length: n }, (_, i) => row(i)),
    total: n,
    has_more: false,
    cursor_next: '',
    facets: { category: [], remote_type: [], employment_type: [], seniority: [], country: [] },
    sort: 'relevance',
  });
  return renderToString(
    <QueryClientProvider client={qc}>
      <I18nProvider>
        <ListingBrowser kind={kind} search={search} pathname="/search/" />
      </I18nProvider>
    </QueryClientProvider>
  );
}

const jobKey = { kind: 'job', q: 'driver Mombasa', country: 'KE', sort: 'relevance', limit: 25 };

describe('ListingBrowser link-out', () => {
  it('zero results: offers the same search on boards serving the country', () => {
    const html = renderList('job', '?q=driver&l=Mombasa&country=KE', jobKey, 0);
    expect(html).toContain('data-testid="external-boards"');
    expect(html).toContain('https://www.brightermonday.co.ke/jobs?q=driver&amp;where=Mombasa');
    expect(html).toContain('rel="nofollow noopener noreferrer external"');
    expect(html).not.toContain('brightermonday.co.ug');
  });

  it('a few results: still offered under the list', () => {
    const html = renderList('job', '?q=driver&l=Mombasa&country=KE', jobKey, FEW_RESULTS - 1);
    expect(html).toContain('data-testid="external-boards"');
  });

  it('plenty of results: not offered', () => {
    const html = renderList('job', '?q=driver&l=Mombasa&country=KE', jobKey, FEW_RESULTS);
    expect(html).not.toContain('external-boards');
  });

  it('other listing types (scholarships, tenders): not offered', () => {
    const html = renderList(
      'scholarship',
      '?q=driver&l=Mombasa&country=KE',
      { ...jobKey, kind: 'scholarship' },
      0
    );
    expect(html).toContain('search-no-results');
    expect(html).not.toContain('external-boards');
  });

  it('while loading: not offered', () => {
    const qc = new QueryClient();
    const html = renderToString(
      <QueryClientProvider client={qc}>
        <I18nProvider>
          <ListingBrowser kind="job" search="?q=driver&country=KE" />
        </I18nProvider>
      </QueryClientProvider>
    );
    expect(html).not.toContain('external-boards');
  });
});
