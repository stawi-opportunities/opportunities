import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';

const pollCheckoutStatus = vi.fn();
vi.mock('@/api/billing', () => ({
  pollCheckoutStatus: (...a: unknown[]) => pollCheckoutStatus(...a),
}));

import { ReportPurchaseNotice, reportPurchaseRef } from '../ReportPurchaseNotice';

const RETURN = '/dashboard/?session=REF&status=completed#cv?ats_report=chk_1';

beforeEach(() => {
  vi.useFakeTimers();
  pollCheckoutStatus.mockReset();
  window.history.replaceState({}, '', RETURN);
});
afterEach(() => vi.useRealTimers());

const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));

describe('reportPurchaseRef', () => {
  it.each([
    ['?session=R&status=completed', '#cv?ats_report=chk_1', 'chk_1'],
    ['?session=R&status=cancelled', '#cv?ats_report=chk_1', null],
    ['?session=R&status=completed', '', null],
    ['?billing=success', '#cv', null],
  ])('%s%s', (search, hash, want) => expect(reportPurchaseRef(search, hash)).toBe(want));
});

describe('ReportPurchaseNotice', () => {
  it('asks about the purchase, not the session, and says the report is on its way', async () => {
    pollCheckoutStatus
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ status: 'paid' });
    render(<ReportPurchaseNotice />);
    expect(screen.getByRole('status')).toHaveTextContent('confirming your payment');
    await wait(2_100);
    expect(pollCheckoutStatus).toHaveBeenLastCalledWith('chk_1');
    expect(screen.getByRole('status')).toHaveTextContent('on its way to your email');
    expect(window.location.search + window.location.hash).toBe('#cv');
  });

  it('never asks a slow payer to pay again', async () => {
    pollCheckoutStatus.mockResolvedValue({ status: 'pending' });
    render(<ReportPurchaseNotice />);
    await wait(65_000);
    expect(screen.getByRole('status')).toHaveTextContent('You do not need to pay again');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('says when the payment failed', async () => {
    pollCheckoutStatus.mockResolvedValue({ status: 'failed' });
    render(<ReportPurchaseNotice />);
    await wait(0);
    expect(screen.getByRole('status')).toHaveTextContent('did not go through');
  });

  it('shows nothing on an ordinary visit', () => {
    window.history.replaceState({}, '', '/dashboard/#cv');
    const { container } = render(<ReportPurchaseNotice />);
    expect(container).toBeEmptyDOMElement();
    expect(pollCheckoutStatus).not.toHaveBeenCalled();
  });
});
