import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MatchFeedbackControls } from '../MatchFeedbackControls';
import { ToastProvider } from '@/providers/ToastProvider';
import { resetMatchFeedbackStore, useMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToastStore } from '@/stores/toastStore';
import * as api from '@/api/matchFeedback';

vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return {
    ...actual,
    fetchMatchFeedback: vi.fn(),
    putMatchFeedback: vi.fn(),
    clearMatchFeedback: vi.fn(),
  };
});

const put = api.putMatchFeedback as ReturnType<typeof vi.fn>;
const clear = api.clearMatchFeedback as ReturnType<typeof vi.fn>;

function okPut(vote: string, reason = '', extra: Record<string, unknown> = {}) {
  return {
    feedback: { opportunity_id: 'o1', vote, reason },
    avoid_countries: [],
    avoid_changed: false,
    ...extra,
  };
}

function renderControls(props: Partial<Parameters<typeof MatchFeedbackControls>[0]> = {}) {
  return render(
    <ToastProvider>
      <MatchFeedbackControls opportunityId="o1" source="shortlist" title="Accountant" {...props} />
    </ToastProvider>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
  useToastStore.setState({ toasts: [] });
  useMatchFeedbackStore.setState({ available: true });
});

describe('MatchFeedbackControls', () => {
  it('renders nothing until the endpoint is known to exist', () => {
    useMatchFeedbackStore.setState({ available: null });
    const { container, rerender } = renderControls();
    expect(container).toBeEmptyDOMElement();
    useMatchFeedbackStore.setState({ available: false });
    rerender(
      <ToastProvider>
        <MatchFeedbackControls opportunityId="o1" source="shortlist" />
      </ToastProvider>
    );
    expect(screen.queryByRole('button', { name: /good match/i })).toBeNull();
  });

  it('one tap records a good match, shows it pressed and offers Undo', async () => {
    put.mockResolvedValue(okPut('good'));
    clear.mockResolvedValue(undefined);
    renderControls();
    const good = screen.getByRole('button', { name: 'Good match: Accountant' });
    expect(good).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(good);
    await waitFor(() => expect(good).toHaveAttribute('aria-pressed', 'true'));
    expect(put).toHaveBeenCalledWith('o1', { vote: 'good', source: 'shortlist' });
    const toast = await screen.findByRole('status', { name: '' });
    expect(toast).toHaveTextContent('It helps us tune your matches');
    fireEvent.click(within(toast).getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(clear).toHaveBeenCalledWith('o1'));
    await waitFor(() => expect(good).toHaveAttribute('aria-pressed', 'false'));
  });

  it('pressing the vote already cast does nothing', async () => {
    useMatchFeedbackStore.setState({ votes: { o1: { opportunity_id: 'o1', vote: 'good' } } });
    renderControls();
    fireEvent.click(screen.getByRole('button', { name: 'Good match: Accountant' }));
    await act(async () => {});
    expect(put).not.toHaveBeenCalled();
  });

  it('not for me hides at once, then takes one optional reason chip', async () => {
    const onHidden = vi.fn();
    put
      .mockResolvedValueOnce(okPut('not_for_me'))
      .mockResolvedValueOnce(okPut('not_for_me', 'pay'));
    renderControls({ onHidden });
    fireEvent.click(screen.getByRole('button', { name: 'Not for me: Accountant' }));
    await waitFor(() => expect(onHidden).toHaveBeenCalledWith('o1'));
    expect(put).toHaveBeenLastCalledWith('o1', { vote: 'not_for_me', source: 'shortlist' });
    expect(await screen.findByText('Hidden from your shortlist and emails.')).toBeInTheDocument();

    const reasons = screen.getByTestId('not-for-me-reasons');
    for (const label of [
      'Wrong level',
      'Wrong field',
      'Wrong location',
      'Pay',
      'Already applied',
      'Other',
    ]) {
      expect(within(reasons).getByRole('button', { name: label })).toHaveAttribute(
        'aria-pressed',
        'false'
      );
    }
    fireEvent.click(within(reasons).getByRole('button', { name: 'Pay' }));
    await waitFor(() =>
      expect(put).toHaveBeenLastCalledWith('o1', {
        vote: 'not_for_me',
        reason: 'pay',
        source: 'shortlist',
      })
    );
    await waitFor(() =>
      expect(within(reasons).getByRole('button', { name: 'Pay' })).toHaveAttribute(
        'aria-pressed',
        'true'
      )
    );
    expect(onHidden).toHaveBeenCalledTimes(1);
    // A reason refines the vote: still one undo toast.
    expect(useToastStore.getState().toasts).toHaveLength(1);
  });

  it('"Other" takes a few words', async () => {
    useMatchFeedbackStore.setState({ votes: { o1: { opportunity_id: 'o1', vote: 'not_for_me' } } });
    put.mockResolvedValue(okPut('not_for_me', 'other'));
    renderControls();
    fireEvent.click(screen.getByRole('button', { name: 'Other' }));
    const input = screen.getByLabelText('Tell us what was off (optional)');
    expect(input).toHaveAttribute('maxLength', '140');
    fireEvent.change(input, { target: { value: '  night shifts only  ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('o1', {
        vote: 'not_for_me',
        reason: 'other',
        reason_text: 'night shifts only',
        source: 'shortlist',
      })
    );
  });

  it('says when wrong-location votes moved the location preference', async () => {
    useMatchFeedbackStore.setState({ votes: { o1: { opportunity_id: 'o1', vote: 'not_for_me' } } });
    put.mockResolvedValue(
      okPut('not_for_me', 'wrong_location', { avoid_countries: ['DE'], avoid_changed: true })
    );
    renderControls();
    fireEvent.click(screen.getByRole('button', { name: 'Wrong location' }));
    expect(
      await screen.findByText('We’ll show fewer on-site roles in Germany.')
    ).toBeInTheDocument();
  });

  it('a failed save reverts and says so', async () => {
    put.mockRejectedValue(new Error('API 502: boom'));
    renderControls();
    const notForMe = screen.getByRole('button', { name: 'Not for me: Accountant' });
    fireEvent.click(notForMe);
    expect(await screen.findByText('Could not save your feedback. Try again.')).toBeInTheDocument();
    expect(notForMe).toHaveAttribute('aria-pressed', 'false');
    expect(screen.queryByTestId('not-for-me-reasons')).toBeNull();
  });

  it('hides itself if the write finds the endpoint gone', async () => {
    put.mockRejectedValue(new api.FeedbackUnavailableError());
    renderControls();
    fireEvent.click(screen.getByRole('button', { name: 'Good match: Accountant' }));
    await waitFor(() => expect(screen.queryByTestId('match-feedback')).toBeNull());
  });

  it('undo of a changed vote puts the earlier vote back', async () => {
    useMatchFeedbackStore.setState({
      votes: { o1: { opportunity_id: 'o1', vote: 'not_for_me', reason: 'pay' } },
    });
    put.mockResolvedValue(okPut('good'));
    const onRestored = vi.fn();
    renderControls({ onRestored });
    fireEvent.click(screen.getByRole('button', { name: 'Good match: Accountant' }));
    const toast = await screen.findByRole('status', { name: '' });
    fireEvent.click(within(toast).getByRole('button', { name: 'Undo' }));
    await waitFor(() =>
      expect(put).toHaveBeenLastCalledWith('o1', {
        vote: 'not_for_me',
        reason: 'pay',
        source: 'shortlist',
      })
    );
    expect(onRestored).not.toHaveBeenCalled();
    expect(useMatchFeedbackStore.getState().votes.o1?.vote).toBe('not_for_me');
  });
});
