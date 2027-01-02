import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { OpportunitiesFeed } from '../OpportunitiesFeed';
import * as api from '@/api/candidates';
import { tierAccess } from '@/utils/freeTier';

// The matching API enforces the free tier (#242): an unpaid candidate gets
// only the unlocked matches plus locked_count. The feed draws exactly that.
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, ready: true, login: vi.fn() }),
}));
const sub = { status: 'none' };
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: sub, isLoading: false, isError: false }),
}));
vi.mock('@/api/candidates', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/candidates')>();
  return {
    SavedJobsLimitError: actual.SavedJobsLimitError,
    fetchOpportunities: vi.fn(),
    starOpportunity: vi.fn(),
    unstarOpportunity: vi.fn(),
    applyToOpportunity: vi.fn(),
    dismissMatch: vi.fn(),
  };
});
vi.mock('@/api/snapshot', () => ({ fetchSnapshot: vi.fn().mockResolvedValue(null) }));

const match = (n: number) => ({
  opportunity_id: `opp_${n}`,
  slug: `job-${n}`,
  title: `Match title ${n}`,
  company: `Company ${n}`,
  kind: 'job',
  score: 0.95 - n * 0.01,
  reason: `Matches your ${n} years as a nurse · Nairobi, Kenya · Senior`,
  starred: false,
  created_at: '2026-11-28T10:00:00Z',
});

beforeEach(() => {
  vi.clearAllMocks();
  sub.status = 'none';
  window.history.replaceState({}, '', '/dashboard/');
});

describe('free-tier shortlist (server-enforced)', () => {
  it('shows what the server sent and locked_count placeholders, nothing else', async () => {
    (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockResolvedValue({
      items: [1, 2, 3].map(match),
      locked_count: 2,
    });
    render(<OpportunitiesFeed tier={tierAccess('none')} />);
    expect(await screen.findByText('Match title 1')).toBeInTheDocument();
    expect(screen.getByText('Match title 3')).toBeInTheDocument();
    // Every visible match shows its fit reason even when fit scores are hidden.
    expect(screen.getAllByTestId('why-matched').map((e) => e.textContent)).toEqual([
      'Matches your 1 years as a nurse · Nairobi, Kenya · Senior',
      'Matches your 2 years as a nurse · Nairobi, Kenya · Senior',
      'Matches your 3 years as a nurse · Nairobi, Kenya · Senior',
    ]);
    expect(screen.getByText('Your top 3 matches')).toBeInTheDocument();
    const locked = screen.getByTestId('locked-matches');
    expect(within(locked).getAllByTestId('locked-match')).toHaveLength(2);
    expect(within(locked).getByRole('heading')).toHaveTextContent('2 more jobs match your CV');
    // Placeholders carry no listing content or reasons.
    expect(locked).not.toHaveTextContent(/Match title|Company|Matches your/);
  });

  it('no locked_count, no lock (e.g. every match fits in the free shortlist)', async () => {
    (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockResolvedValue({
      items: [1, 2].map(match),
    });
    render(<OpportunitiesFeed tier={tierAccess('none')} />);
    expect(await screen.findByText('Match title 2')).toBeInTheDocument();
    expect(screen.queryByTestId('locked-matches')).toBeNull();
  });

  it('paid users see every match and no lock, even if a count were sent', async () => {
    sub.status = 'active';
    (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockResolvedValue({
      items: [1, 2, 3, 4, 5].map(match),
      locked_count: 3,
    });
    render(<OpportunitiesFeed tier={tierAccess('active')} />);
    expect(await screen.findByText('Match title 5')).toBeInTheDocument();
    expect(screen.queryByTestId('locked-matches')).toBeNull();
  });
});
