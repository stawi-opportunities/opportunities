import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { LocationNudgeNotice } from '../LocationNudgeNotice';
import { ToastProvider } from '@/providers/ToastProvider';
import { resetMatchFeedbackStore, useMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToastStore } from '@/stores/toastStore';
import * as api from '@/api/matchFeedback';

vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return { ...actual, fetchLocationNudge: vi.fn(), resetLocationNudge: vi.fn() };
});
const fetchNudge = api.fetchLocationNudge as ReturnType<typeof vi.fn>;
const reset = api.resetLocationNudge as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
  useToastStore.setState({ toasts: [] });
});

describe('LocationNudgeNotice', () => {
  it('shows nothing while the endpoint is not deployed or the nudge is empty', async () => {
    fetchNudge.mockResolvedValue({ available: false, countries: [] });
    const { container, rerender } = render(<LocationNudgeNotice />);
    await waitFor(() => expect(fetchNudge).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
    fetchNudge.mockResolvedValue({ available: true, countries: [] });
    rerender(<LocationNudgeNotice key="2" />);
    await waitFor(() => expect(fetchNudge).toHaveBeenCalledTimes(2));
    expect(container).toBeEmptyDOMElement();
  });

  it('says which countries and resets them, then lets the shortlist reload', async () => {
    fetchNudge.mockResolvedValue({ available: true, countries: ['DE', 'GB'] });
    reset.mockResolvedValue({ rematched: true });
    const onReset = vi.fn();
    render(
      <ToastProvider>
        <LocationNudgeNotice onReset={onReset} />
      </ToastProvider>
    );
    expect(
      await screen.findByText('Fewer on-site roles in Germany and United Kingdom')
    ).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole('button', {
        name: 'Reset: show on-site roles in Germany and United Kingdom again',
      })
    );
    await waitFor(() => expect(onReset).toHaveBeenCalled());
    expect(reset).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId('location-nudge')).toBeNull();
    expect(
      screen.getByText('On-site roles in Germany and United Kingdom will show again.')
    ).toBeInTheDocument();
  });

  it('uses the countries it is given (the empty state) and follows later votes', async () => {
    render(<LocationNudgeNotice countries={['DE']} />);
    expect(screen.getByText('Fewer on-site roles in Germany')).toBeInTheDocument();
    expect(fetchNudge).not.toHaveBeenCalled();
    useMatchFeedbackStore.getState().setAvoidCountries(['DE', 'FR']);
    expect(
      await screen.findByText('Fewer on-site roles in Germany and France')
    ).toBeInTheDocument();
  });

  it('a failed reset keeps the notice and says so', async () => {
    reset.mockRejectedValue(new Error('API 502'));
    render(
      <ToastProvider>
        <LocationNudgeNotice countries={['DE']} />
      </ToastProvider>
    );
    fireEvent.click(screen.getByRole('button', { name: /Reset/ }));
    expect(
      await screen.findByText('Could not reset this. Try again in a moment.')
    ).toBeInTheDocument();
    expect(screen.getByTestId('location-nudge')).toBeInTheDocument();
  });
});

describe('LocationNudgeNotice semantics', () => {
  it('announces only the sentence; Reset is outside the live region', () => {
    render(<LocationNudgeNotice countries={['DE']} />);
    const status = screen.getByRole('status');
    expect(status).toHaveTextContent('Fewer on-site roles in Germany');
    expect(status).not.toContainElement(screen.getByRole('button', { name: /Reset/ }));
  });
});
