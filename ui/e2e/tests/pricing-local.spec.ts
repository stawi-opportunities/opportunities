import { expect, test } from '@playwright/test';
import { API, mockBackends } from '../support/mock';

// The pricing page re-prices for the visitor's country from /billing/plans
// and names only the methods that answer lists (the methods checkout always
// offers there): Nigeria's mobile money is offered on the checkout page only
// where pawaPay allows, so the API, and the page, say card.

type Price = { amount_minor: number; currency: string; display: string; methods: string[] };

const usd: Price = { amount_minor: 1100, currency: 'USD', display: 'US$11', methods: ['card'] };

function plans(price: Price, withUSD = false) {
  const prices = withUSD ? [price, usd] : [price];
  return {
    plans: [{ id: 'starter', price, prices }],
    ats_report: { id: 'ats_report', price, prices },
  };
}

const cases: { name: string; body: unknown; amount: string; hint: string }[] = [
  {
    name: 'Nigeria: NGN, card (mobile money is never promised)',
    body: plans({ amount_minor: 1649300, currency: 'NGN', display: 'NGN 16,493', methods: ['card'] }),
    amount: 'NGN 16,493',
    hint: 'Pay by card on a secure hosted checkout. Renews every month until you cancel.',
  },
  {
    name: 'Kenya: KES by mobile money, or card in USD',
    body: plans({ amount_minor: 142900, currency: 'KES', display: 'KES 1,429', methods: ['mobile_money'] }, true),
    amount: 'KES 1,429',
    hint: 'Pay by mobile money, or by card in US dollars, on a secure hosted checkout. Renews every month until you cancel.',
  },
  {
    name: 'synthetic: every method the answer lists, in its order',
    body: plans({ amount_minor: 16300, currency: 'GHS', display: 'GHS 163', methods: ['mobile_money', 'card'] }),
    amount: 'GHS 163',
    hint: 'Pay by mobile money or card on a secure hosted checkout. Renews every month until you cancel.',
  },
];

for (const tc of cases) {
  test(`pricing hint: ${tc.name}`, async ({ page }) => {
    await mockBackends(page);
    await page.route(`${API}/matching/billing/plans`, (r) =>
      r.fulfill({ status: 200, headers: { 'access-control-allow-origin': '*' }, json: tc.body })
    );
    await page.goto('/pricing/');
    await expect(page.locator('article[data-plan="starter"] [data-role="amount"]')).toHaveText(tc.amount);
    await expect(page.locator('#pricing-provider-hint')).toHaveText(tc.hint);
  });
}
