import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import * as billing from '@/api/billing';
import * as tools from '@/api/tools';
import * as checkout from '@/utils/checkout';
import { CardAlternativeLauncher, isCardAlternativeReturn } from './CardAlternativeLauncher';

// The matching API and the hosted checkout are external: the boundaries are stubbed.
vi.mock('@/api/billing', () => ({ fetchCardAlternative: vi.fn() }));
vi.mock('@/api/tools', () => ({ purchaseATSReport: vi.fn() }));
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn(), openPayPage: vi.fn() }));

const fetchCardAlternative = billing.fetchCardAlternative as ReturnType<typeof vi.fn>;
const purchaseATSReport = tools.purchaseATSReport as ReturnType<typeof vi.fn>;
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;
const openPayPage = checkout.openPayPage as ReturnType<typeof vi.fn>;

function visit(url: string) {
  window.history.replaceState(null, '', url);
}

describe('CardAlternativeLauncher', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });
  afterEach(() => visit('/dashboard/'));

  it('starts the plan checkout by card in USD for the payer’s own checkout', async () => {
    visit(
      '/dashboard/?billing=success&prompt_id=chk_1&checkout_alternative=card&checkout_ref=sess_9'
    );
    fetchCardAlternative.mockResolvedValueOnce({
      prompt_id: 'chk_1',
      product: 'plan',
      plan_id: 'starter',
      currency: 'USD',
      display: 'US$10',
    });
    render(<CardAlternativeLauncher />);

    expect(await screen.findByTestId('card-alternative-status')).toHaveTextContent(
      'Opening card payment in USD'
    );
    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter', currency: 'USD' })
    );
    expect(fetchCardAlternative).toHaveBeenCalledWith({ ref: 'sess_9' });
    // The checkout-return query is replaced: nothing else polls the KES session.
    expect(window.location.search).toBe('');
  });

  it('a subscription link names its plan: the payer’s own checkout of it is used', async () => {
    visit('/dashboard/?checkout_alternative=card&checkout_plan=starter');
    fetchCardAlternative.mockResolvedValueOnce({
      prompt_id: 'sess_b',
      product: 'plan',
      plan_id: 'starter',
      currency: 'USD',
      display: 'US$10',
    });
    render(<CardAlternativeLauncher />);

    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter', currency: 'USD' })
    );
    expect(fetchCardAlternative).toHaveBeenCalledWith({ plan: 'starter' });
    expect(window.location.search).toBe('');
  });

  it('starts the CV report by card in USD and opens its page', async () => {
    visit('/dashboard/?checkout_alternative=card&checkout_ref=chk_2');
    fetchCardAlternative.mockResolvedValueOnce({
      prompt_id: 'chk_2',
      product: 'ats_report',
      plan_id: 'ats_report',
      currency: 'USD',
      display: 'US$2',
    });
    purchaseATSReport.mockResolvedValueOnce({ redirect_url: 'https://pay.example/c/usd' });
    render(<CardAlternativeLauncher />);

    await waitFor(() => expect(openPayPage).toHaveBeenCalledWith('https://pay.example/c/usd'));
    expect(purchaseATSReport).toHaveBeenCalledWith('USD');
    expect(startCheckout).not.toHaveBeenCalled();
  });

  it.each([
    ['404 not_found', 'We could not open the card payment'],
    ['409 already_paid', 'This payment is already complete.'],
    ['409 card_not_offered', 'Card payment is not available'],
  ])('a ref the server refuses (%s) starts nothing', async (err, copy) => {
    visit('/dashboard/?checkout_alternative=card&checkout_ref=someone_else');
    fetchCardAlternative.mockRejectedValueOnce(new Error(err));
    render(<CardAlternativeLauncher />);

    expect(await screen.findByRole('alert')).toHaveTextContent(copy);
    expect(startCheckout).not.toHaveBeenCalled();
    expect(purchaseATSReport).not.toHaveBeenCalled();
  });

  it('does nothing without the hand-back query', () => {
    visit('/dashboard/?billing=success&prompt_id=chk_3');
    render(<CardAlternativeLauncher />);
    expect(fetchCardAlternative).not.toHaveBeenCalled();
    expect(window.location.search).toBe('?billing=success&prompt_id=chk_3');
    expect(isCardAlternativeReturn()).toBe(false);
  });
});
