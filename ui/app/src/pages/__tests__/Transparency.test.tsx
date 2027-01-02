import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { TransparencyResponse } from '@/api/transparency';
import Transparency from '../Transparency';

const fetchSnapshot = vi.fn<() => Promise<TransparencyResponse>>();

vi.mock('@/api/transparency', () => ({
  fetchTransparencySnapshot: () => fetchSnapshot(),
}));

function snapshot(over: Partial<NonNullable<TransparencyResponse['snapshot']>> = {}) {
  return {
    snapshot_date: '2027-01-02',
    generated_at: '2027-01-02T12:00:00Z',
    window_days: 30,
    window_start: '2026-12-03T12:00:00Z',
    window_end: '2027-01-02T12:00:00Z',
    suppression_threshold: 5,
    interviews: {
      ats_confirmed: { value: 10, suppressed: false },
      two_source_verified: { value: 6, suppressed: false },
      email_only: { value: 5, suppressed: false },
    },
    hires: {
      ats_confirmed: { value: 8, suppressed: false },
      two_source_verified: { value: 5, suppressed: false },
      email_only: { value: 0, suppressed: false },
    },
    median_time_to_interview_days: { value: 5.5, suppressed: false },
    refunds: {
      rate: { value: 0.5, suppressed: false },
      refunded: { value: 5, suppressed: false },
      paid_checkouts: { value: 10, suppressed: false },
    },
    scam_listings_removed: { value: 7, suppressed: false },
    ...over,
  };
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Transparency />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  fetchSnapshot.mockReset();
});

afterEach(() => {
  cleanup();
});

describe('Transparency page', () => {
  it('shows verified interviews and hires, median time, refund rate and scam removals', async () => {
    fetchSnapshot.mockResolvedValue({ published: true, snapshot: snapshot() });
    renderPage();

    expect(await screen.findByTestId('transparency-snapshot')).toBeInTheDocument();
    expect(screen.getByTestId('transparency-interviews-ats')).toHaveTextContent('10');
    expect(screen.getByTestId('transparency-interviews-two-source')).toHaveTextContent('6');
    expect(screen.getByTestId('transparency-hires-ats')).toHaveTextContent('8');
    expect(screen.getByTestId('transparency-hires-two-source')).toHaveTextContent('5');
    expect(screen.getByTestId('transparency-median-time-value')).toHaveTextContent('5.5 days');
    expect(screen.getByTestId('transparency-refund-rate-value')).toHaveTextContent('50%');
    expect(screen.getByTestId('transparency-refund-rate')).toHaveTextContent(
      '5 refunded of 10 paid checkouts'
    );
    expect(screen.getByTestId('transparency-scam-removed-value')).toHaveTextContent('7');

    // Email-only outcomes are a separately labelled section, never merged.
    const emailOnly = screen.getByTestId('transparency-email-only');
    expect(emailOnly).toHaveTextContent('Email-only outcomes');
    expect(emailOnly).toHaveTextContent('never added to the verified figures');
    expect(screen.getByTestId('transparency-email-interviews')).toHaveTextContent('5');
    expect(screen.getByTestId('transparency-email-hires')).toHaveTextContent('0');
    expect(screen.getByTestId('transparency-meta')).toHaveTextContent('fewer than 5 records');
  });

  it('shows Withheld for every suppressed figure without showing raw values', async () => {
    fetchSnapshot.mockResolvedValue({
      published: true,
      snapshot: snapshot({
        interviews: {
          ats_confirmed: { suppressed: true },
          two_source_verified: { suppressed: true },
          email_only: { suppressed: true },
        },
        hires: {
          ats_confirmed: { value: 20, suppressed: false },
          two_source_verified: { suppressed: true },
          email_only: { suppressed: true },
        },
        median_time_to_interview_days: { suppressed: true },
        refunds: {
          rate: { suppressed: true },
          refunded: { suppressed: true },
          paid_checkouts: { value: 30, suppressed: false },
        },
        scam_listings_removed: { suppressed: true },
      }),
    });
    renderPage();

    expect(await screen.findByTestId('transparency-snapshot')).toBeInTheDocument();
    expect(screen.getByTestId('transparency-interviews-ats')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-interviews-two-source')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-median-time-value')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-refund-rate-value')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-refund-rate')).toHaveTextContent('below the threshold');
    expect(screen.getByTestId('transparency-scam-removed-value')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-email-interviews')).toHaveTextContent('Withheld');
    expect(screen.getByTestId('transparency-email-hires')).toHaveTextContent('Withheld');
    // A publishable cell in the same section still renders.
    expect(screen.getByTestId('transparency-hires-ats')).toHaveTextContent('20');
    expect(screen.getByTestId('transparency-hires-two-source')).toHaveTextContent('Withheld');
  });

  it('says truthfully when no snapshot has been published yet', async () => {
    fetchSnapshot.mockResolvedValue({ published: false });
    renderPage();

    expect(await screen.findByTestId('transparency-unpublished')).toHaveTextContent(
      'No transparency snapshot has been published yet.'
    );
    expect(screen.queryByTestId('transparency-snapshot')).not.toBeInTheDocument();
  });

  it('shows an error with retry and then the snapshot when retry succeeds', async () => {
    fetchSnapshot.mockRejectedValueOnce(new Error('HTTP 502'));
    fetchSnapshot.mockResolvedValueOnce({ published: true, snapshot: snapshot() });
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The transparency snapshot could not be loaded right now.'
    );
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByTestId('transparency-snapshot')).toBeInTheDocument();
    await waitFor(() => expect(fetchSnapshot).toHaveBeenCalledTimes(2));
  });
});
