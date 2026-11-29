import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import { OpportunitiesFeed } from '../OpportunitiesFeed';
import * as api from '@/api/candidates';

// Signed-in user on the free tier (no paid subscription).
const sub = { status: 'none' };
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, ready: true, login: vi.fn() }),
}));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: sub, isLoading: false, isError: false }),
}));
vi.mock('@/api/candidates', () => ({
  fetchOpportunities: vi.fn(),
  starOpportunity: vi.fn(),
  unstarOpportunity: vi.fn(),
  applyToOpportunity: vi.fn(),
  dismissMatch: vi.fn(),
}));
vi.mock('@/api/snapshot', () => ({ fetchSnapshot: vi.fn().mockResolvedValue(null) }));

const match = (n: number) => ({
  opportunity_id: `opp_${n}`,
  slug: `job-${n}`,
  title: `Match title ${n}`,
  company: `Company ${n}`,
  kind: 'job',
  score: 0.95 - n * 0.01,
  starred: false,
  created_at: '2026-11-28T10:00:00Z',
});

beforeEach(() => {
  vi.clearAllMocks();
  window.history.replaceState({}, '', '/dashboard/');
  sub.status = 'none';
  (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockResolvedValue({
    items: [1, 2, 3, 4, 5].map(match),
  });
});

describe('free-tier shortlist', () => {
  it('shows the first 3 matches and locks the rest behind an upgrade prompt', async () => {
    render(<OpportunitiesFeed />);
    expect(await screen.findByText('Match title 1')).toBeInTheDocument();
    expect(screen.getByText('Match title 3')).toBeInTheDocument();
    // Locked matches never reach the DOM.
    expect(screen.queryByText('Match title 4')).toBeNull();
    expect(screen.queryByText('Company 5')).toBeNull();
    const locked = screen.getByTestId('locked-matches');
    expect(within(locked).getByRole('heading')).toHaveTextContent('2 more matches are waiting');
    expect(within(locked).getByRole('link', { name: 'See plans and upgrade' })).toHaveAttribute(
      'href',
      '/pricing/'
    );
  });

  it('paid users see every match and no lock', async () => {
    sub.status = 'active';
    render(<OpportunitiesFeed />);
    expect(await screen.findByText('Match title 5')).toBeInTheDocument();
    expect(screen.queryByTestId('locked-matches')).toBeNull();
  });
});
