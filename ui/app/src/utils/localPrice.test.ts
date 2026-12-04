import { describe, expect, it } from 'vitest';
import type { BillingPlan, BillingPlansResponse } from '@/api/billing';
import { productPriceFrom } from '@/utils/localPrice';
import { formatMoney } from '@/utils/money';

const plan = (over: Partial<BillingPlan>): BillingPlan => ({
  id: 'starter',
  name: 'Starter',
  description: '',
  interval: 'month',
  amount: 10,
  currency: 'USD',
  usd_cents: 1000,
  ...over,
});

const USD10 = { amount_minor: 1000, currency: 'USD', display: 'US$10', methods: ['card'] };
const USD2 = { amount_minor: 200, currency: 'USD', display: 'US$2', methods: ['card'] };

const kenya: BillingPlansResponse = {
  country: 'KE',
  currency: 'KES',
  route: 'CHECKOUT',
  plans: [
    plan({
      price: {
        amount_minor: 130000,
        currency: 'KES',
        display: 'KES 1,300',
        methods: ['mobile_money'],
      },
      prices: [
        { amount_minor: 130000, currency: 'KES', display: 'KES 1,300', methods: ['mobile_money'] },
        USD10,
      ],
    }),
  ],
  ats_report: plan({
    id: 'starter',
    price: { amount_minor: 26000, currency: 'KES', display: 'KES 260', methods: ['mobile_money'] },
    prices: [
      { amount_minor: 26000, currency: 'KES', display: 'KES 260', methods: ['mobile_money'] },
      USD2,
    ],
  }),
};

const france: BillingPlansResponse = {
  country: 'FR',
  currency: 'USD',
  route: 'CHECKOUT',
  plans: [plan({ price: USD10, prices: [USD10] })],
  ats_report: plan({ price: USD2, prices: [USD2] }),
};

describe('formatMoney', () => {
  it.each([
    [1000, 'USD', 'US$10'],
    [250, 'USD', 'US$2.50'],
    [130000, 'KES', 'KES 1,300'],
    [3700000, 'UGX', 'UGX 37,000'],
    [1500000, 'ngn', 'NGN 15,000'],
    [19000, 'ZAR', 'ZAR 190'],
    [0, '', 'US$0'],
  ])('%d %s → %s', (minor, currency, text) => {
    expect(formatMoney(minor, currency)).toBe(text);
  });
});

describe('productPriceFrom', () => {
  it('charges a Kenyan visitor KES by mobile money, with card in USD instead', () => {
    expect(productPriceFrom(kenya, 'starter')).toEqual({
      display: 'KES 1,300',
      currency: 'KES',
      methods: ['mobile_money'],
      usdCard: 'US$10',
    });
    expect(productPriceFrom(kenya, 'ats_report')).toMatchObject({
      display: 'KES 260',
      usdCard: 'US$2',
    });
  });

  it('charges a French visitor USD by card, with no second option', () => {
    expect(productPriceFrom(france, 'starter')).toEqual({
      display: 'US$10',
      currency: 'USD',
      methods: ['card'],
      usdCard: '',
    });
  });

  it('defaults a signed-in Kenyan who prefers USD to US$ by card', () => {
    const preferUSD: BillingPlansResponse = {
      ...kenya,
      currency: 'USD',
      preferred_currency: 'USD',
      plans: [
        plan({
          price: { ...USD10, preferred: true },
          prices: [
            {
              amount_minor: 130000,
              currency: 'KES',
              display: 'KES 1,300',
              methods: ['mobile_money'],
            },
            { ...USD10, preferred: true },
          ],
        }),
      ],
    };
    expect(productPriceFrom(preferUSD, 'starter')).toEqual({
      display: 'US$10',
      currency: 'USD',
      methods: ['card'],
      usdCard: '',
    });
  });

  it('follows the marked price even when an older field order puts the local price first', () => {
    const marked: BillingPlansResponse = {
      ...kenya,
      plans: [
        plan({
          price: {
            amount_minor: 130000,
            currency: 'KES',
            display: 'KES 1,300',
            methods: ['mobile_money'],
          },
          prices: [
            {
              amount_minor: 130000,
              currency: 'KES',
              display: 'KES 1,300',
              methods: ['mobile_money'],
            },
            { ...USD10, preferred: true },
          ],
        }),
      ],
    };
    expect(productPriceFrom(marked, 'starter')).toMatchObject({
      display: 'US$10',
      currency: 'USD',
    });
  });

  it('formats amount_minor when the server sends no display text', () => {
    const noDisplay: BillingPlansResponse = {
      ...france,
      plans: [
        plan({ price: { amount_minor: 3700000, currency: 'UGX', display: '', methods: [] } }),
      ],
    };
    expect(productPriceFrom(noDisplay, 'starter')).toMatchObject({
      display: 'UGX 37,000',
      methods: ['card'],
      usdCard: '',
    });
  });

  it('falls back to the static US$ catalog until the API answers (or from an older API)', () => {
    const fallback = { currency: '', methods: ['card'], usdCard: '' };
    expect(productPriceFrom(null, 'starter')).toEqual({ display: 'US$10', ...fallback });
    expect(productPriceFrom(null, 'ats_report')).toEqual({ display: 'US$2', ...fallback });
    const older: BillingPlansResponse = { country: 'KE', route: 'CHECKOUT', plans: [plan({})] };
    expect(productPriceFrom(older, 'starter')).toEqual({ display: 'US$10', ...fallback });
  });
});
