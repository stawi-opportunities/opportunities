import { StrictMode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';

const fetchCardAlternative = vi.fn();
vi.mock('@/api/billing', () => ({
  fetchCardAlternative: (...args: unknown[]) => fetchCardAlternative(...args),
}));
const purchaseATSReport = vi.fn();
vi.mock('@/api/tools', () => ({
  purchaseATSReport: (...args: unknown[]) => purchaseATSReport(...args),
}));
const startCheckoutAndNavigate = vi.fn();
const openPayPage = vi.fn();
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: (...args: unknown[]) => startCheckoutAndNavigate(...args),
  openPayPage: (...args: unknown[]) => openPayPage(...args),
}));

import {
  CardAlternativeHandoff,
  readCardAlternative,
  resetCardAlternativeHandoff,
} from '../CardAlternativeHandoff';

const planAlt = {
  prompt_id: 'chk_1',
  product: 'plan',
  plan_id: 'starter',
  currency: 'USD',
  display: 'US$10',
};

beforeEach(() => {
  vi.clearAllMocks();
  resetCardAlternativeHandoff();
  window.history.replaceState({}, '', '/dashboard/');
});

describe('readCardAlternative', () => {
  it('reads a plan or a ref hand-back, preferring the ref', () => {
    expect(readCardAlternative('?checkout_alternative=card&checkout_plan=starter')).toEqual({
      plan: 'starter',
    });
    expect(
      readCardAlternative('?checkout_alternative=card&checkout_ref=chk_1&checkout_plan=starter')
    ).toEqual({ ref: 'chk_1' });
  });

  it('ignores anything else', () => {
    expect(readCardAlternative('')).toBeNull();
    expect(readCardAlternative('?checkout_alternative=card')).toBeNull();
    expect(readCardAlternative('?checkout_alternative=momo&checkout_plan=starter')).toBeNull();
  });
});

describe('CardAlternativeHandoff', () => {
  it('starts a USD checkout for the plan and clears the hand-back from the URL', async () => {
    fetchCardAlternative.mockResolvedValue(planAlt);
    startCheckoutAndNavigate.mockResolvedValue({ status: 'redirect' });
    window.history.replaceState(
      {},
      '',
      '/dashboard/?checkout_alternative=card&checkout_plan=starter#cv'
    );

    render(<CardAlternativeHandoff />);

    await waitFor(() =>
      expect(startCheckoutAndNavigate).toHaveBeenCalledWith({ plan_id: 'starter', currency: 'USD' })
    );
    expect(fetchCardAlternative).toHaveBeenCalledWith({ plan: 'starter' });
    expect(window.location.search).toBe('');
    expect(window.location.hash).toBe('#cv');
  });

  it('keeps unrelated query parameters when clearing the hand-back', async () => {
    fetchCardAlternative.mockResolvedValue(planAlt);
    startCheckoutAndNavigate.mockResolvedValue({ status: 'redirect' });
    window.history.replaceState(
      {},
      '',
      '/dashboard/?tab=subscription&checkout_alternative=card&checkout_ref=chk_1'
    );

    render(<CardAlternativeHandoff />);

    await waitFor(() => expect(fetchCardAlternative).toHaveBeenCalledWith({ ref: 'chk_1' }));
    expect(window.location.search).toBe('?tab=subscription');
  });

  it('runs once under StrictMode', async () => {
    fetchCardAlternative.mockResolvedValue(planAlt);
    startCheckoutAndNavigate.mockResolvedValue({ status: 'redirect' });
    window.history.replaceState(
      {},
      '',
      '/dashboard/?checkout_alternative=card&checkout_plan=starter'
    );

    render(
      <StrictMode>
        <CardAlternativeHandoff />
      </StrictMode>
    );

    await waitFor(() => expect(startCheckoutAndNavigate).toHaveBeenCalledTimes(1));
    expect(fetchCardAlternative).toHaveBeenCalledTimes(1);
  });

  it('opens the USD pay page for the ATS report', async () => {
    fetchCardAlternative.mockResolvedValue({
      ...planAlt,
      product: 'ats_report',
      plan_id: 'ats_report',
    });
    purchaseATSReport.mockResolvedValue({ redirect_url: 'https://pay.example/c/abc' });
    window.history.replaceState({}, '', '/dashboard/?checkout_alternative=card&checkout_ref=chk_9');

    render(<CardAlternativeHandoff />);

    await waitFor(() => expect(openPayPage).toHaveBeenCalledWith('https://pay.example/c/abc'));
    expect(purchaseATSReport).toHaveBeenCalledWith('USD');
    expect(startCheckoutAndNavigate).not.toHaveBeenCalled();
  });

  it('says a phone payment is waiting on 409 payment_in_progress and does not retry', async () => {
    fetchCardAlternative.mockResolvedValue(planAlt);
    startCheckoutAndNavigate.mockRejectedValue(new Error('409 payment_in_progress'));
    window.history.replaceState(
      {},
      '',
      '/dashboard/?checkout_alternative=card&checkout_plan=starter'
    );

    render(<CardAlternativeHandoff />);

    expect(await screen.findByRole('alert')).toHaveTextContent(
      /waiting for approval on your phone, approve or decline it there/i
    );
    await new Promise((r) => setTimeout(r, 50));
    expect(startCheckoutAndNavigate).toHaveBeenCalledTimes(1);
    expect(fetchCardAlternative).toHaveBeenCalledTimes(1);
    expect(window.location.search).toBe('');
  });

  it.each([
    ['409 card_not_offered', /not offered/i],
    ['409 already_paid', /already paid/i],
    ['404 not_found', /could not find that checkout/i],
    ['401 Unauthorized', /sign in again/i],
  ])('explains a refused hand-back (%s) without starting a checkout', async (err, text) => {
    fetchCardAlternative.mockRejectedValue(new Error(err));
    window.history.replaceState(
      {},
      '',
      '/dashboard/?checkout_alternative=card&checkout_plan=starter'
    );

    render(<CardAlternativeHandoff />);

    expect(await screen.findByRole('alert')).toHaveTextContent(text);
    expect(startCheckoutAndNavigate).not.toHaveBeenCalled();
    expect(purchaseATSReport).not.toHaveBeenCalled();
    expect(window.location.search).toBe('');
  });

  it('does nothing without a hand-back', () => {
    render(<CardAlternativeHandoff />);
    expect(fetchCardAlternative).not.toHaveBeenCalled();
    expect(screen.queryByTestId('card-alternative-status')).toBeNull();
  });
});
