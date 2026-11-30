import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { OpportunitiesFeed } from '../OpportunitiesFeed';
import { ToastProvider } from '@/providers/ToastProvider';
import * as api from '@/api/candidates';
import * as fb from '@/api/matchFeedback';
import { resetMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToastStore } from '@/stores/toastStore';

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ state: 'authenticated', hasSession: true, ready: true, login: vi.fn() }),
}));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({ data: { status: 'active' }, isLoading: false, isError: false }),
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
vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return {
    ...actual,
    fetchMatchFeedback: vi.fn(),
    putMatchFeedback: vi.fn(),
    clearMatchFeedback: vi.fn(),
  };
});

const fetchFeedback = fb.fetchMatchFeedback as ReturnType<typeof vi.fn>;
const put = fb.putMatchFeedback as ReturnType<typeof vi.fn>;
const clear = fb.clearMatchFeedback as ReturnType<typeof vi.fn>;

const match = (n: number) => ({
  match_id: `m_${n}`,
  opportunity_id: `opp_${n}`,
  slug: `job-${n}`,
  title: `Match title ${n}`,
  company: `Company ${n}`,
  kind: 'job',
  score: 0.95 - n * 0.01,
  starred: false,
  created_at: '2026-11-28T10:00:00Z',
});

function renderFeed() {
  return render(
    <ToastProvider>
      <OpportunitiesFeed initialFilter="matches" preferScoreSort hideFilterChips />
    </ToastProvider>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
  useToastStore.setState({ toasts: [] });
  window.history.replaceState({}, '', '/dashboard/');
  (api.fetchOpportunities as ReturnType<typeof vi.fn>).mockResolvedValue({
    items: [1, 2].map(match),
  });
});

describe('shortlist match feedback', () => {
  it('keeps today’s cards (Dismiss, no feedback buttons) while the endpoint is not deployed', async () => {
    fetchFeedback.mockResolvedValue({ available: false, items: {} });
    renderFeed();
    expect(await screen.findByText('Match title 1')).toBeInTheDocument();
    await waitFor(() => expect(fetchFeedback).toHaveBeenCalledWith(['opp_1', 'opp_2']));
    expect(screen.getAllByRole('button', { name: 'Dismiss match' })).toHaveLength(2);
    expect(screen.queryByRole('button', { name: /Good match/ })).toBeNull();
    expect(screen.queryByRole('button', { name: /Not for me/ })).toBeNull();
  });

  it('offers Good match / Not for me per card, hides on Not for me and Undo restores', async () => {
    fetchFeedback.mockResolvedValue({
      available: true,
      items: { opp_2: { opportunity_id: 'opp_2', vote: 'good' } },
    });
    put.mockResolvedValue({
      feedback: { opportunity_id: 'opp_1', vote: 'not_for_me', reason: '' },
      avoid_countries: [],
      avoid_changed: false,
    });
    clear.mockResolvedValue(undefined);
    renderFeed();
    const notForMe = await screen.findByRole('button', { name: 'Not for me: Match title 1' });
    expect(screen.queryByRole('button', { name: 'Dismiss match' })).toBeNull();
    expect(screen.getByRole('button', { name: 'Good match: Match title 2' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );

    fireEvent.click(notForMe);
    const hidden = await screen.findByTestId('match-hidden');
    expect(hidden).toHaveTextContent('Hidden: Match title 1');
    expect(within(hidden).getByRole('button', { name: 'Wrong level' })).toBeInTheDocument();
    expect(put).toHaveBeenCalledWith('opp_1', { vote: 'not_for_me', source: 'shortlist' });

    const toast = await screen.findByText('Hidden from your shortlist and emails.');
    fireEvent.click(
      within(toast.parentElement as HTMLElement).getByRole('button', { name: 'Undo' })
    );
    await waitFor(() => expect(clear).toHaveBeenCalledWith('opp_1'));
    await waitFor(() => expect(screen.queryByTestId('match-hidden')).toBeNull());
    expect(screen.getByText('Match title 1')).toBeInTheDocument();
  });

  it('reads votes once per listing', async () => {
    fetchFeedback.mockResolvedValue({ available: true, items: {} });
    const { rerender } = renderFeed();
    await screen.findByRole('button', { name: 'Not for me: Match title 1' });
    rerender(
      <ToastProvider>
        <OpportunitiesFeed initialFilter="matches" preferScoreSort hideFilterChips />
      </ToastProvider>
    );
    expect(fetchFeedback).toHaveBeenCalledTimes(1);
  });
});

describe('hidden card line', () => {
  it('keeps a persistent Undo, takes keyboard focus, and puts the earlier vote back', async () => {
    fetchFeedback.mockResolvedValue({
      available: true,
      items: { opp_1: { opportunity_id: 'opp_1', vote: 'good' } },
    });
    put.mockImplementation(async (_id: string, body: { vote: string }) => ({
      feedback: { opportunity_id: 'opp_1', vote: body.vote, reason: '' },
      avoid_countries: [],
      avoid_changed: false,
    }));
    renderFeed();
    const notForMe = await screen.findByRole('button', { name: 'Not for me: Match title 1' });
    notForMe.focus();
    fireEvent.click(notForMe);
    const undo = await screen.findByRole('button', { name: 'Undo: show Match title 1 again' });
    await waitFor(() => expect(undo).toHaveFocus());
    // The toast goes away; the line's Undo still works.
    useToastStore.setState({ toasts: [] });
    fireEvent.click(undo);
    await waitFor(() => expect(screen.queryByTestId('match-hidden')).toBeNull());
    expect(put).toHaveBeenLastCalledWith('opp_1', { vote: 'good', source: 'shortlist' });
    expect(screen.getByRole('button', { name: 'Good match: Match title 1' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });
});
