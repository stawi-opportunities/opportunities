import { describe, expect, it } from 'vitest';
import type { BillingPlan, BillingPlansResponse } from '@/api/billing';
import { cardInUsdFrom, productPriceFrom } from '@/utils/localPrice';
import { formatMoney } from '@/utils/money';

const plan = (over: Partial<BillingPlan>): BillingPlan => ({
  id: 'starter',
  name: 'Starter',
  description: '',
  interval: 'month',
  amount: 11,
  currency: 'USD',
  usd_cents: 1100,
  ...over,
});

const USD11 = { amount_minor: 1100, currency: 'USD', display: 'US$11', methods: ['card'] };
const USD8 = { amount_minor: 800, currency: 'USD', display: 'US$8', methods: ['card'] };

const kenya: BillingPlansResponse = {
  country: 'KE',
  currency: 'KES',
  route: 'CHECKOUT',
  plans: [
    plan({
      price: {
        amount_minor: 142900,
        currency: 'KES',
        display: 'KES 1,429',
        methods: ['mobile_money'],
      },
      prices: [
        { amount_minor: 142900, currency: 'KES', display: 'KES 1,429', methods: ['mobile_money'] },
        USD11,
      ],
    }),
  ],
  ats_report: plan({
    id: 'starter',
    price: {
      amount_minor: 105000,
      currency: 'KES',
      display: 'KES 1,050',
      methods: ['mobile_money'],
    },
    prices: [
      { amount_minor: 105000, currency: 'KES', display: 'KES 1,050', methods: ['mobile_money'] },
      USD8,
    ],
  }),
};

const france: BillingPlansResponse = {
  country: 'FR',
  currency: 'USD',
  route: 'CHECKOUT',
  plans: [plan({ price: USD11, prices: [USD11] })],
  ats_report: plan({ price: USD8, prices: [USD8] }),
};

describe('formatMoney', () => {
  it.each([
    [1100, 'USD', 'US$11'],
    [250, 'USD', 'US$2.50'],
    [142900, 'KES', 'KES 1,429'],
    [4069900, 'UGX', 'UGX 40,699'],
    [1649300, 'ngn', 'NGN 16,493'],
    [19000, 'ZAR', 'ZAR 190'],
    [0, '', 'US$0'],
  ])('%d %s → %s', (minor, currency, text) => {
    expect(formatMoney(minor, currency)).toBe(text);
  });
});

describe('productPriceFrom', () => {
  it('charges a Kenyan visitor KES by mobile money', () => {
    expect(productPriceFrom(kenya, 'starter')).toEqual({
      display: 'KES 1,429',
      currency: 'KES',
      methods: ['mobile_money'],
    });
    expect(productPriceFrom(kenya, 'ats_report')).toMatchObject({
      display: 'KES 1,050',
    });
  });

  it('charges a French visitor USD by card', () => {
    expect(productPriceFrom(france, 'starter')).toEqual({
      display: 'US$11',
      currency: 'USD',
      methods: ['card'],
    });
  });

  it('uses the preferred USD price for a signed-in Kenyan', () => {
    const preferUSD: BillingPlansResponse = {
      ...kenya,
      currency: 'USD',
      preferred_currency: 'USD',
      plans: [
        plan({
          price: { ...USD11, preferred: true },
          prices: [
            {
              amount_minor: 142900,
              currency: 'KES',
              display: 'KES 1,429',
              methods: ['mobile_money'],
            },
            { ...USD11, preferred: true },
          ],
        }),
      ],
    };
    expect(productPriceFrom(preferUSD, 'starter')).toEqual({
      display: 'US$11',
      currency: 'USD',
      methods: ['card'],
    });
  });

  it('follows the marked price even when an older field order puts the local price first', () => {
    const marked: BillingPlansResponse = {
      ...kenya,
      plans: [
        plan({
          price: {
            amount_minor: 142900,
            currency: 'KES',
            display: 'KES 1,429',
            methods: ['mobile_money'],
          },
          prices: [
            {
              amount_minor: 142900,
              currency: 'KES',
              display: 'KES 1,429',
              methods: ['mobile_money'],
            },
            { ...USD11, preferred: true },
          ],
        }),
      ],
    };
    expect(productPriceFrom(marked, 'starter')).toMatchObject({
      display: 'US$11',
      currency: 'USD',
    });
  });

  it('formats amount_minor when the server sends no display text', () => {
    const noDisplay: BillingPlansResponse = {
      ...france,
      plans: [
        plan({ price: { amount_minor: 4069900, currency: 'UGX', display: '', methods: [] } }),
      ],
    };
    expect(productPriceFrom(noDisplay, 'starter')).toMatchObject({
      display: 'UGX 40,699',
      methods: ['card'],
    });
  });

  it('falls back to the static US$ catalog until the API answers (or from an older API)', () => {
    const fallback = { currency: '', methods: ['card'] };
    expect(productPriceFrom(null, 'starter')).toEqual({ display: 'US$11', ...fallback });
    expect(productPriceFrom(null, 'ats_report')).toEqual({ display: 'US$7', ...fallback });
    const older: BillingPlansResponse = { country: 'KE', route: 'CHECKOUT', plans: [plan({})] };
    expect(productPriceFrom(older, 'starter')).toEqual({ display: 'US$11', ...fallback });
  });
});

describe('cardInUsdFrom', () => {
  it('offers card in USD beside a local default', () => {
    expect(cardInUsdFrom(kenya, 'starter')).toBe('US$11');
    expect(cardInUsdFrom(kenya, 'ats_report')).toBe('US$8');
  });

  it('offers nothing when the default is already USD, or before the API answers', () => {
    expect(cardInUsdFrom(france, 'starter')).toBeNull();
    const kenyanOnCard: BillingPlansResponse = {
      ...kenya,
      currency: 'USD',
      plans: [plan({ price: USD11, prices: kenya.plans[0]!.prices })],
    };
    expect(cardInUsdFrom(kenyanOnCard, 'starter')).toBeNull();
    expect(cardInUsdFrom(null, 'starter')).toBeNull();
  });
});
