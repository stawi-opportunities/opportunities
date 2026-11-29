import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import * as billing from '@/api/billing';
import * as checkout from '@/utils/checkout';
import { resetBillingPlansCache } from '@/utils/localPrice';
import { UsdCardLink } from '@/components/billing/UsdCardLink';
import { PlanPriceText } from '@/components/billing/PlanPriceText';

vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/billing', () => ({ fetchBillingPlans: vi.fn() }));

const plans = (price: billing.BillingPrice, prices: billing.BillingPrice[]) => ({
  country: 'KE',
  route: 'CHECKOUT' as const,
  plans: [
    {
      id: 'starter' as const,
      name: 'Starter',
      description: '',
      interval: 'month',
      amount: 10,
      currency: 'USD',
      usd_cents: 1000,
      price,
      prices,
    },
  ],
});

describe('UsdCardLink', () => {
  beforeEach(() => {
    resetBillingPlansCache();
    vi.mocked(checkout.startCheckoutAndNavigate).mockReset();
  });

  it('offers USD card to a Kenyan payer and opens a USD checkout', async () => {
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(
      plans({ amount: '1300.00', currency: 'KES', card_only: false }, [
        { amount: '1300.00', currency: 'KES', card_only: false },
        { amount: '10.00', currency: 'USD', card_only: true },
      ])
    );
    render(
      <>
        <PlanPriceText plan="starter" />
        <UsdCardLink plan="starter" />
      </>
    );
    const link = await screen.findByTestId('pay-usd-card');
    expect(link.textContent).toBe('Pay by card in USD instead (US$10)');
    expect(screen.getByText('KES 1,300')).toBeTruthy();
    fireEvent.click(link);
    await waitFor(() =>
      expect(checkout.startCheckoutAndNavigate).toHaveBeenCalledWith({
        plan_id: 'starter',
        currency: 'USD',
      })
    );
  });

  it('renders nothing where the price is already USD', async () => {
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(
      plans({ amount: '10.00', currency: 'USD', card_only: true }, [
        { amount: '10.00', currency: 'USD', card_only: true },
      ])
    );
    render(<UsdCardLink plan="starter" />);
    await waitFor(() => expect(billing.fetchBillingPlans).toHaveBeenCalled());
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
  });
});
