import { describe, expect, it } from 'vitest';
import type { BillingPlansResponse } from '@/api/billing';
import { formatPrice, planPriceFrom } from '@/utils/localPrice';

const kenya: BillingPlansResponse = {
  country: 'KE',
  route: 'CHECKOUT',
  plans: [
    {
      id: 'starter',
      name: 'Starter',
      description: '',
      interval: 'month',
      amount: 10,
      currency: 'USD',
      usd_cents: 1000,
      price: { amount: '1300.00', currency: 'KES', card_only: false },
      prices: [
        { amount: '1300.00', currency: 'KES', card_only: false },
        { amount: '10.00', currency: 'USD', card_only: true },
      ],
    },
  ],
};

describe('formatPrice', () => {
  it('shows whole amounts without decimals', () => {
    expect(formatPrice({ amount: '1300.00', currency: 'KES' })).toBe('KES 1,300');
    expect(formatPrice({ amount: '37000.00', currency: 'UGX' })).toBe('UGX 37,000');
    expect(formatPrice({ amount: '10.00', currency: 'USD' })).toBe('US$10');
  });
  it('keeps cents when there are some', () => {
    expect(formatPrice({ amount: '2.50', currency: 'USD' })).toBe('US$2.50');
  });
  it('is empty for a malformed amount', () => {
    expect(formatPrice({ amount: 'x', currency: 'USD' })).toBe('');
  });
});

describe('planPriceFrom', () => {
  it('uses the local price and offers USD card where the local currency has no card', () => {
    const p = planPriceFrom(kenya, 'starter');
    expect(p.label).toBe('KES 1,300');
    expect(p.usdCard?.currency).toBe('USD');
    expect(p.fromServer).toBe(true);
  });
  it('offers no USD option when the price is already USD', () => {
    const usd: BillingPlansResponse = {
      ...kenya,
      country: 'FR',
      plans: [
        {
          ...kenya.plans[0]!,
          price: { amount: '10.00', currency: 'USD', card_only: true },
          prices: [{ amount: '10.00', currency: 'USD', card_only: true }],
        },
      ],
    };
    expect(planPriceFrom(usd, 'starter')).toEqual({
      label: 'US$10',
      usdCard: null,
      fromServer: true,
    });
  });
  it('falls back to the static US$ price without a server answer', () => {
    expect(planPriceFrom(null, 'starter')).toEqual({
      label: 'US$10',
      usdCard: null,
      fromServer: false,
    });
  });
});
