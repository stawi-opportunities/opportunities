import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { EmptyShortlist } from '../EmptyShortlist';
import * as api from '@/api/candidates';
import { resetMatchFeedbackStore } from '@/stores/matchFeedbackStore';

vi.mock('@/api/candidates', () => ({ fetchMatchesEmptyState: vi.fn(), widenMatches: vi.fn() }));
vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return { ...actual, fetchLocationNudge: vi.fn(), resetLocationNudge: vi.fn() };
});

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
});

describe('EmptyShortlist location nudge', () => {
  it('offers the reset when the nudge is keeping roles out', async () => {
    (api.fetchMatchesEmptyState as ReturnType<typeof vi.fn>).mockResolvedValue({
      empty: true,
      alerts: { email: true, delay_hours: 0 },
      suggestions: [],
      avoid_countries: ['DE'],
    });
    render(<EmptyShortlist onWidened={vi.fn()} />);
    expect(await screen.findByText('Fewer on-site roles in Germany')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Reset/ })).toBeInTheDocument();
  });

  it('shows no nudge without one', async () => {
    (api.fetchMatchesEmptyState as ReturnType<typeof vi.fn>).mockResolvedValue({
      empty: true,
      alerts: { email: true, delay_hours: 0 },
      suggestions: [],
    });
    render(<EmptyShortlist onWidened={vi.fn()} />);
    await screen.findByTestId('empty-shortlist');
    expect(screen.queryByTestId('location-nudge')).toBeNull();
  });
});
