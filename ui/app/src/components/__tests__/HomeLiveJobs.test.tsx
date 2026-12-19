import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import HomeLiveJobs, { AWAY_MS, freshKey } from '../HomeLiveJobs';
import { I18nProvider } from '@/i18n/I18nProvider';
import { drawFresh } from '@/utils/freshJobs';
import { feed } from '@/api/search';
import type { FeedResponse, SearchResult } from '@/types/search';

vi.mock('@/api/search', () => ({ feed: vi.fn() }));
const feedMock = vi.mocked(feed);
const NOW = Date.parse('2026-12-19T12:00:00Z');

const jobs = (cc: string, n: number, age = 1) =>
  Array.from({ length: n }, (_, i) => ({
    id: `${cc}${i}`,
    slug: `job-${cc.toLowerCase()}${String(i).padStart(7, '0')}`,
    title: `${cc} job ${i}`,
    company: `${cc} employer ${i}`,
    location_text: '',
    country: cc,
    category: '',
    kind: 'job',
    posted_at: new Date(NOW - age * 86_400_000).toISOString(),
  })) as SearchResult[];

const res = (country: string, tiers: [string, string, SearchResult[]][]) =>
  ({
    context: { country, languages: [], region: '' },
    tiers: tiers.map(([id, label, list]) => ({
      id,
      label,
      jobs: list,
      cursor: '',
      has_more: false,
    })),
    facets: {},
    sort: 'recent',
  }) as unknown as FeedResponse;

function show(seed?: FeedResponse) {
  const qc = new QueryClient({ defaultOptions: { queries: { retryDelay: 1 } } });
  if (seed) qc.setQueryData(freshKey(undefined), drawFresh(seed, { random: () => 0.4, now: NOW }));
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider>
        <HomeLiveJobs />
      </I18nProvider>
    </QueryClientProvider>
  );
}
const titles = () => screen.queryAllByTestId('job-row-title').map((e) => e.textContent);

function visibility(state: 'hidden' | 'visible') {
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(state);
  act(() => void document.dispatchEvent(new Event('visibilitychange')));
}

describe('HomeLiveJobs', () => {
  beforeEach(() => {
    vi.spyOn(Date, 'now').mockReturnValue(NOW);
    feedMock.mockReset();
    document.cookie = 'fresh_jobs=; max-age=0; path=/';
  });
  afterEach(() => vi.restoreAllMocks());

  it('names the visitor’s country and says how recent each job is', async () => {
    feedMock.mockResolvedValue(res('US', [['local', 'Near you', jobs('US', 20)]]));
    show();
    expect(screen.getByText('Loading new jobs')).toBeInTheDocument();
    expect(
      await screen.findByRole('heading', { name: 'Fresh in the United States' })
    ).toBeVisible();
    expect(titles()).toHaveLength(8);
    expect(screen.getAllByText('Posted yesterday')).toHaveLength(8);
    expect(screen.getByRole('link', { name: 'All jobs in the United States' })).toHaveAttribute(
      'href',
      '/l/us/'
    );
    expect(document.cookie).toMatch(/fresh_jobs=/);
  });

  it('a small country says where the rest are from', async () => {
    feedMock.mockResolvedValue(
      res('BR', [
        ['local', '', jobs('BR', 2)],
        ['regional', 'South America', jobs('AR', 1)],
        ['global', '', jobs('IN', 9)],
      ])
    );
    show();
    const names = async () => (await screen.findAllByRole('heading')).map((h) => h.textContent);
    await screen.findByText('Fresh in Brazil');
    expect(await names()).toEqual([
      'Fresh in Brazil',
      'Also new in South America',
      'Also new around the world',
    ]);
  });

  it('a country with nothing new says so instead of calling the world local', async () => {
    feedMock.mockResolvedValue(
      res('DE', [
        ['local', '', jobs('DE', 5, 30)],
        ['global', '', jobs('KE', 9)],
      ])
    );
    show();
    expect(await screen.findByRole('heading', { name: 'Fresh around the world' })).toBeVisible();
    expect(
      screen.getByText('Nothing new in Germany in the last two weeks, so these are from elsewhere.')
    ).toBeVisible();
    expect(screen.queryByText(/near you/i)).not.toBeInTheDocument();
  });

  it('an unreachable API offers another try', async () => {
    feedMock.mockRejectedValue(new Error('down'));
    show();
    const again = await screen.findByRole('button', { name: 'Try again' });
    feedMock.mockResolvedValue(res('KE', [['local', '', jobs('KE', 9)]]));
    fireEvent.click(again);
    expect(await screen.findByRole('heading', { name: 'Fresh in Kenya' })).toBeVisible();
  });

  it('nothing new anywhere points to the full list', async () => {
    feedMock.mockResolvedValue(res('KE', []));
    show();
    expect(await screen.findByText(/No new jobs in the last two weeks/)).toBeVisible();
    expect(screen.getByRole('link', { name: 'Browse all jobs' })).toHaveAttribute('href', '/jobs/');
  });

  it('keeps the server’s pick, and draws anew only after a long absence', async () => {
    const pools = res('IN', [['local', '', jobs('IN', 40)]]);
    feedMock.mockResolvedValue(pools);
    show(pools);
    const first = titles();
    expect(first).toHaveLength(8);

    visibility('hidden');
    vi.mocked(Date.now).mockReturnValue(NOW + AWAY_MS - 1);
    visibility('visible');
    expect(feedMock).not.toHaveBeenCalled();
    expect(titles()).toEqual(first);

    visibility('hidden');
    vi.mocked(Date.now).mockReturnValue(NOW + 2 * AWAY_MS);
    visibility('visible');
    await waitFor(() => expect(titles()).not.toEqual(first));
    expect(feedMock).toHaveBeenCalledTimes(1);
    expect(titles().filter((t) => first.includes(t))).toEqual([]);
  });
});
