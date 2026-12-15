import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, waitFor } from '@testing-library/react';

let hasSession = false;
const login = vi.fn();
const startLoginReturningTo = vi.fn<(fn: () => Promise<void>, to: string) => Promise<{ ok: true }>>(
  async () => ({ ok: true })
);
const startCheckoutAndNavigate = vi.fn<(input: unknown) => Promise<unknown>>(async () => ({}));

vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ hasSession, login }),
}));
vi.mock('@/auth/startLogin', () => ({
  startLoginReturningTo: (fn: () => Promise<void>, to: string) => startLoginReturningTo(fn, to),
}));
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: (input: unknown) => startCheckoutAndNavigate(input),
}));

import PricingLoginCta from '../PricingLoginCta';

function planCta(plan = 'starter'): HTMLAnchorElement {
  document.body.innerHTML = `<a href="/onboarding/?plan=${plan}" data-login-cta data-plan="${plan}">Choose Starter</a>`;
  return document.querySelector('a') as HTMLAnchorElement;
}

beforeEach(() => {
  document.body.innerHTML = '';
  window.history.replaceState({}, '', '/pricing/');
  vi.clearAllMocks();
  hasSession = false;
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
      expect(startCheckoutAndNavigate).toHaveBeenCalledWith({ plan_id: 'starter' })
    );
    expect(startLoginReturningTo).not.toHaveBeenCalled();
  });

  it('starts checkout once after returning from login and clears the intent', async () => {
    hasSession = true;
    window.history.replaceState({}, '', '/pricing/?plan=starter&checkout=1');

    render(<PricingLoginCta />);

    await waitFor(() => expect(startCheckoutAndNavigate).toHaveBeenCalledTimes(1));
    expect(window.location.search).toBe('');
  });
});
