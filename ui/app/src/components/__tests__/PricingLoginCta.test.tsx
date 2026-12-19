import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, waitFor } from '@testing-library/react';

let hasSession = false;
const login = vi.fn();
const startLoginReturningTo = vi.fn<(fn: () => Promise<void>, to: string) => Promise<{ ok: true }>>(
  async () => ({ ok: true })
);
const startCheckoutAndNavigate = vi.fn<(input: unknown, opts: unknown) => Promise<unknown>>(
  async () => ({})
);
const fetchBillingPlans = vi.fn<() => Promise<unknown>>();

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ hasSession, login }),
}));
vi.mock('@/auth/startLogin', () => ({
  startLoginReturningTo: (fn: () => Promise<void>, to: string) => startLoginReturningTo(fn, to),
}));
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: (input: unknown, opts: unknown) =>
    startCheckoutAndNavigate(input, opts),
}));
vi.mock('@/api/billing', () => ({ fetchBillingPlans: () => fetchBillingPlans() }));

import PricingLoginCta from '../PricingLoginCta';
import { resetBillingPlansCache } from '@/utils/localPrice';

const KENYA = {
  country: 'KE',
  route: 'CHECKOUT',
  plans: [
    {
      id: 'starter',
      usd_cents: 1100,
      price: { amount_minor: 143300, currency: 'KES', display: 'KES 1,433', rate_id: 'r1' },
    },
  ],
};

function planCta(plan = 'starter'): HTMLAnchorElement {
  document.body.innerHTML = `<a href="/onboarding/?plan=${plan}" data-login-cta data-plan="${plan}">Choose Starter</a>`;
  return document.querySelector('a') as HTMLAnchorElement;
}

beforeEach(() => {
  document.body.innerHTML = '';
  window.history.replaceState({}, '', '/pricing/');
  vi.clearAllMocks();
  hasSession = false;
  resetBillingPlansCache();
  fetchBillingPlans.mockRejectedValue(new Error('down'));
});

describe('PricingLoginCta', () => {
  it('sends a signed-out subscribe intent through login back to checkout', async () => {
    const link = planCta();
    render(<PricingLoginCta />);

    fireEvent.click(link);

    await waitFor(() =>
      expect(startLoginReturningTo).toHaveBeenCalledWith(login, '/pricing/?plan=starter&checkout=1')
    );
    expect(startCheckoutAndNavigate).not.toHaveBeenCalled();
  });

  it('opens checkout directly for a signed-in payer', async () => {
    hasSession = true;
    const link = planCta();
    render(<PricingLoginCta />);

    fireEvent.click(link);

    await waitFor(() =>
      expect(startCheckoutAndNavigate).toHaveBeenCalledWith(
        { plan_id: 'starter' },
        { priceShown: true }
      )
    );
    expect(startLoginReturningTo).not.toHaveBeenCalled();
  });

  it('starts checkout once after returning from login and clears the intent', async () => {
    hasSession = true;
    window.history.replaceState({}, '', '/pricing/?plan=starter&checkout=1');

    render(<PricingLoginCta />);

    await waitFor(() => expect(startCheckoutAndNavigate).toHaveBeenCalledTimes(1));
    expect(startCheckoutAndNavigate).toHaveBeenCalledWith(
      { plan_id: 'starter' },
      { priceShown: false }
    );
    expect(window.location.search).toBe('');
  });

  it('keeps the price tapped on through the sign-in', async () => {
    fetchBillingPlans.mockResolvedValue(KENYA);
    const link = planCta();
    const { unmount } = render(<PricingLoginCta />);
    fireEvent.click(link);
    const back = '/pricing/?plan=starter&checkout=1&currency=KES&rate=r1';
    await waitFor(() => expect(startLoginReturningTo).toHaveBeenCalledWith(login, back));
    unmount();

    hasSession = true;
    window.history.replaceState({}, '', back);
    render(<PricingLoginCta />);
    await waitFor(() =>
      expect(startCheckoutAndNavigate).toHaveBeenCalledWith(
        { plan_id: 'starter', currency: 'KES', rate_id: 'r1' },
        { priceShown: true }
      )
    );
  });
});
