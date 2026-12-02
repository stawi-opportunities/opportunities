import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { SavedJobsPanel } from '../SavedJobsPanel';
import * as api from '@/api/candidates';
import * as snapshot from '@/api/snapshot';
import { FREE_TIER } from '@design/brand';
import type { TierAccess } from '@/utils/freeTier';

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, ready: true, login: vi.fn() }),
}));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: 'none' }, isLoading: false, isError: false }),
}));
vi.mock('@/api/candidates', () => ({
  fetchOpportunities: vi.fn(),
  starOpportunity: vi.fn(),
  unstarOpportunity: vi.fn(),
}));
vi.mock('@/api/snapshot', () => ({ fetchSnapshot: vi.fn() }));

const fetchOpps = api.fetchOpportunities as ReturnType<typeof vi.fn>;
const unstar = api.unstarOpportunity as ReturnType<typeof vi.fn>;
const fetchSnap = snapshot.fetchSnapshot as ReturnType<typeof vi.fn>;

const enriched = {
  opportunity_id: 'opp_1',
  slug: 'data-analyst-at-safaricom-1',
  title: 'Data Analyst',
  company: 'Safaricom',
  kind: 'job',
  city: 'Nairobi',
  country: 'KE',
  starred: false,
  created_at: '2026-11-28T10:00:00Z',
};

beforeEach(() => {
  vi.clearAllMocks();
  fetchSnap.mockResolvedValue(null);
  unstar.mockResolvedValue(undefined);
});

describe('SavedJobsPanel', () => {
  it('builds cards from the feed rows without fetching public snapshots', async () => {
    fetchOpps.mockResolvedValue({ items: [enriched] });
    render(<SavedJobsPanel />);
    expect(await screen.findByText('Data Analyst')).toBeInTheDocument();
    expect(screen.getByText(/Safaricom/)).toBeInTheDocument();
    expect(fetchSnap).not.toHaveBeenCalled();
    expect(fetchOpps).toHaveBeenCalledWith({ filter: 'starred', limit: 50, cursor: undefined });
  });

  it('every saved row offers "remove" (never a no-op save) and removing calls the API', async () => {
    fetchOpps.mockResolvedValue({ items: [enriched] });
    render(<SavedJobsPanel />);
    const remove = await screen.findByRole('button', { name: 'Remove from saved' });
    expect(screen.queryByRole('button', { name: 'Save opportunity' })).toBeNull();
    fireEvent.click(remove);
    await waitFor(() => expect(unstar).toHaveBeenCalledWith('opp_1'));
    await waitFor(() => expect(screen.queryByText('Data Analyst')).toBeNull());
  });

  it('falls back to the public snapshot (by slug) only for rows the feed did not enrich', async () => {
    fetchOpps.mockResolvedValue({
      items: [
        enriched,
        { opportunity_id: 'opp_2', slug: 'nurse-2', starred: true, created_at: 'x' },
      ],
    });
    fetchSnap.mockResolvedValue({
      kind: 'job',
      id: 'opp_2',
      slug: 'nurse-2',
      title: 'Registered Nurse',
      issuing_entity: 'Aga Khan',
      apply_url: '',
    });
    render(<SavedJobsPanel />);
    expect(await screen.findByText('Registered Nurse')).toBeInTheDocument();
    expect(fetchSnap).toHaveBeenCalledTimes(1);
    expect(fetchSnap).toHaveBeenCalledWith('nurse-2');
  });

  const row = (n: number) => ({
    ...enriched,
    opportunity_id: `opp_${n}`,
    slug: `job-${n}`,
    title: `Job ${n}`,
  });
  const free = (limit: number): TierAccess => ({
    paid: false,
    limits: { ...FREE_TIER, savedJobsLimit: limit },
  });

  it('counts every saved job across pages, not just the first', async () => {
    fetchOpps
      .mockResolvedValueOnce({ items: [row(1), row(2)], next_cursor: 'c2' })
      .mockResolvedValueOnce({ items: [row(3)], next_cursor: 'c3' })
      .mockResolvedValueOnce({ items: [row(3), row(4)] });
    render(<SavedJobsPanel tier={free(10)} />);
    expect(await screen.findByTestId('saved-count')).toHaveTextContent('4 of 10 saved');
    expect(fetchOpps).toHaveBeenCalledTimes(3);
    expect(fetchOpps).toHaveBeenLastCalledWith({ filter: 'starred', limit: 50, cursor: 'c3' });
  });

  it('stops on a cursor that does not advance', async () => {
    fetchOpps.mockResolvedValue({ items: [row(1)], next_cursor: 'same' });
    render(<SavedJobsPanel />);
    expect(await screen.findByTestId('saved-count')).toHaveTextContent('1 saved');
    expect(fetchOpps).toHaveBeenCalledTimes(2);
  });

  it('the cap message goes away once a job is removed', async () => {
    fetchOpps.mockResolvedValue({ items: [row(1), row(2)] });
    render(<SavedJobsPanel tier={free(2)} />);
    expect(await screen.findByText(/the most the free plan keeps/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByRole('button', { name: 'Remove from saved' })[0]!);
    await waitFor(() =>
      expect(screen.getByTestId('saved-count')).toHaveTextContent('1 of 2 saved')
    );
    expect(screen.queryByText(/the most the free plan keeps/)).toBeNull();
  });
});
