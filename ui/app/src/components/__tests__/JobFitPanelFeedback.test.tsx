import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { JobFitPanel } from '../JobFitPanel';
import * as fb from '@/api/matchFeedback';
import { resetMatchFeedbackStore } from '@/stores/matchFeedbackStore';

const auth = { state: 'authenticated', hasSession: true, ready: true, login: vi.fn() };
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => auth }));
vi.mock('@/api/tools', () => ({ fitJob: vi.fn() }));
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

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
  auth.hasSession = true;
});

describe('JobFitPanel match feedback', () => {
  it('asks "Is this a good match for you?" once the endpoint answers', async () => {
    fetchFeedback.mockResolvedValue({
      available: true,
      items: { o1: { opportunity_id: 'o1', vote: 'not_for_me', reason: 'pay' } },
    });
    render(
      <>
        <JobFitPanel opportunityId="o1" title="Accountant" />
        <JobFitPanel opportunityId="o1" title="Accountant" />
      </>
    );
    expect(await screen.findAllByText('Is this a good match for you?')).toHaveLength(2);
    // Both copies (phone and desktop layouts) share one lookup and one vote.
    expect(fetchFeedback).toHaveBeenCalledTimes(1);
    expect(fetchFeedback).toHaveBeenCalledWith(['o1']);
    for (const b of screen.getAllByRole('button', { name: 'Not for me: Accountant' })) {
      expect(b).toHaveAttribute('aria-pressed', 'true');
    }
    expect(screen.getAllByRole('button', { name: 'Pay' })[0]).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it('shows no feedback while the endpoint is not deployed', async () => {
    fetchFeedback.mockResolvedValue({ available: false, items: {} });
    render(<JobFitPanel opportunityId="o1" title="Accountant" />);
    await waitFor(() => expect(fetchFeedback).toHaveBeenCalled());
    expect(screen.getByText('How well do you fit?')).toBeInTheDocument();
    expect(screen.queryByText('Is this a good match for you?')).toBeNull();
  });

  it('signed out: no lookup, no buttons', () => {
    auth.hasSession = false;
    render(<JobFitPanel opportunityId="o1" title="Accountant" />);
    expect(fetchFeedback).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: /Good match/ })).toBeNull();
  });
});
