import { describe, expect, it } from 'vitest';
import type { BillingPlan, BillingPlansResponse } from '@/api/billing';
import { cardInUsdFrom, planTerms, priceNote, productPriceFrom } from '@/utils/localPrice';
import { aboutMoney, formatMoney } from '@/utils/money';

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
const USD7 = { amount_minor: 700, currency: 'USD', display: 'US$7', methods: ['card'] };

const kenya: BillingPlansResponse = {
  country: 'KE',
  currency: 'KES',
  route: 'CHECKOUT',
  plans: [
    plan({
      price: {
        amount_minor: 143300,
        currency: 'KES',
        display: 'KES 1,433',
        methods: ['mobile_money'],
        rate_id: 'r1',
      },
      prices: [
        { amount_minor: 143300, currency: 'KES', display: 'KES 1,433', methods: ['mobile_money'] },
        USD11,
      ],
    }),
  ],
  ats_report: plan({
    id: 'starter',
    price: {
      amount_minor: 91200,
      currency: 'KES',
      display: 'KES 912',
      methods: ['mobile_money'],
      rate_id: 'r1',
    },
    prices: [
      { amount_minor: 91200, currency: 'KES', display: 'KES 912', methods: ['mobile_money'] },
      USD7,
    ],
  }),
};

const france: BillingPlansResponse = {
  country: 'FR',
  currency: 'USD',
  route: 'CHECKOUT',
  plans: [plan({ price: USD11, prices: [USD11], about: '€10' })],
  ats_report: plan({ price: USD7, prices: [USD7] }),
};

describe('formatMoney', () => {
  it.each([
    [1100, 'USD', 'US$11'],
    [250, 'USD', 'US$2.50'],
    [143300, 'KES', 'KES 1,433'],
    [4777000, 'UGX', 'UGX 47,770'],
    [1532400, 'ngn', 'NGN 15,324'],
    [19000, 'ZAR', 'ZAR 190'],
    [0, '', 'US$0'],
  ])('%d %s → %s', (minor, currency, text) => {
    expect(formatMoney(minor, currency)).toBe(text);
  });
});

describe('productPriceFrom', () => {
  it('charges a Kenyan visitor KES by mobile money', () => {
    expect(productPriceFrom(kenya, 'starter')).toEqual({
      display: 'KES 1,433',
      currency: 'KES',
      methods: ['mobile_money'],
      usdCents: 1100,
      about: '',
      rateId: 'r1',
    });
    expect(productPriceFrom(kenya, 'ats_report')).toMatchObject({
      display: 'KES 912',
    });
  });

  it('charges a French visitor USD by card', () => {
    expect(productPriceFrom(france, 'starter')).toEqual({
      display: 'US$11',
      currency: 'USD',
      methods: ['card'],
      usdCents: 1100,
      about: '€10',
      rateId: '',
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
              amount_minor: 143300,
              currency: 'KES',
              display: 'KES 1,433',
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
      usdCents: 1100,
      about: '',
      rateId: '',
    });
  });

  it('follows the marked price even when an older field order puts the local price first', () => {
    const marked: BillingPlansResponse = {
      ...kenya,
      plans: [
        plan({
          price: {
            amount_minor: 143300,
            currency: 'KES',
            display: 'KES 1,433',
            methods: ['mobile_money'],
          },
          prices: [
            {
              amount_minor: 143300,
              currency: 'KES',
              display: 'KES 1,433',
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
        plan({
          price: {
            amount_minor: 4777000,
            currency: 'UGX',
            display: '',
            methods: [],
            rate_id: 'r1',
          },
        }),
      ],
    };
    expect(productPriceFrom(noDisplay, 'starter')).toMatchObject({
      display: 'UGX 47,770',
      methods: ['card'],
    });
  });

  it('falls back to the static US$ catalog until the API answers (or from an older API)', () => {
    const fallback = { currency: '', methods: ['card'], about: '', rateId: '' };
    expect(productPriceFrom(null, 'starter')).toEqual({
      display: 'US$11',
      usdCents: 1100,
      ...fallback,
    });
    expect(productPriceFrom(null, 'ats_report')).toEqual({
      display: 'US$7',
      usdCents: 700,
      ...fallback,
    });
    const older: BillingPlansResponse = { country: 'KE', route: 'CHECKOUT', plans: [plan({})] };
    expect(productPriceFrom(older, 'starter')).toEqual({
      display: 'US$11',
      usdCents: 1100,
      ...fallback,
    });
  });
});

describe('cardInUsdFrom', () => {
  it('offers card in USD beside a local default', () => {
    expect(cardInUsdFrom(kenya, 'starter')).toBe('US$11');
    expect(cardInUsdFrom(kenya, 'ats_report')).toBe('US$7');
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

describe('priceNote and planTerms', () => {
  it('says what a local amount is in dollars, and that it is paid month by month', () => {
    const p = productPriceFrom(kenya, 'starter');
    expect(priceNote(p)).toBe("US$11 at today's rate");
    const terms = planTerms(p, 'US$11');
    expect(terms).toContain('one month at a time and nothing renews by itself');
    expect(terms).toContain(
      'By card, in US dollars, the plan renews every month until you cancel.'
    );
  });

  it('marks a converted card price as rough, and says the card is charged in dollars', () => {
    const p = productPriceFrom(france, 'starter');
    expect(priceNote(p)).toBe('about €10. Card is charged in US dollars.');
    expect(priceNote(p, true)).toBe('about €10');
    expect(planTerms(p, null)).toBe(
      'Renews every month until you cancel. Pay by card. Card is charged in US dollars.'
    );
  });

  it('adds nothing in dollar countries, without a rate and before the API answers', () => {
    const us = { ...france, country: 'US', plans: [plan({ price: USD11, prices: [USD11] })] };
    expect(priceNote(productPriceFrom(us, 'starter'))).toBe('');
    expect(priceNote(productPriceFrom(null, 'starter'))).toBe('');
  });
});

// The same cases as pkg/fx TestTable_About.
describe('aboutMoney', () => {
  it.each([
    ['EUR', 0.93367, 1100, '€10'],
    ['EUR', 0.93367, 9700, '€91'],
    ['INR', 92.21, 1100, '₹1,010'],
    ['BRL', 5.7049, 700, 'R$40'],
    ['JPY', 161.66, 1100, '¥1,780'],
    ['KES', 130.23, 1100, 'KES 1,430'],
    ['IDR', 16204, 1100, 'IDR 178,000'],
    ['KWD', 0.305, 1100, 'KWD 3.4'],
    ['KWD', 0.305, 100, 'KWD 0.31'],
    ['CAD', 1.37, 700, 'CA$9.6'],
    ['EUR', 0.93367, 0, ''],
  ])('%s at %d: %d cents is %s', (currency, perDollar, cents, text) => {
    expect(aboutMoney(cents, { currency, micros: perDollar * 1e6 })).toBe(text);
  });
});
