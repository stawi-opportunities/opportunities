import { expect, test } from '@playwright/test';
import { API, mockBackends } from '../support/mock';

// The pricing pages re-price for the visitor's country from /billing/plans:
// the exact local amount where mobile money collects, else US dollars by card
// with roughly what that is in the visitor's own currency. They name only the
// methods the answer lists.

type Price = {
  amount_minor: number;
  currency: string;
  display: string;
  methods: string[];
  rate_id?: string;
};

const usd: Price = { amount_minor: 1100, currency: 'USD', display: 'US$11', methods: ['card'] };
const usdPost: Price = { ...usd, amount_minor: 700, display: 'US$7' };

function plans(price: Price, post: Price, about?: string, aboutPost?: string) {
  const local = price.currency !== 'USD';
  return {
    plans: [{ id: 'starter', usd_cents: 1100, price, prices: local ? [price, usd] : [usd], about }],
    ats_report: { id: 'ats_report', usd_cents: 700, price: post, prices: [post] },
    posts: [{ id: 'post_14d', usd_cents: 700, price: post, prices: [post], about: aboutPost }],
  };
}

const card = 'Pay by card, in US dollars, on a secure hosted checkout. Renews every month until you cancel.';

const cases: {
  name: string;
  body: unknown;
  amount: string;
  note: string;
  terms: string;
  hint: string | RegExp;
  post: string;
  postNote: string;
}[] = [
  {
    name: 'Kenya: the exact KES amount by mobile money, or card in USD',
    body: plans(
      { amount_minor: 143300, currency: 'KES', display: 'KES 1,433', methods: ['mobile_money'], rate_id: 'r1' },
      { amount_minor: 91200, currency: 'KES', display: 'KES 912', methods: ['mobile_money'], rate_id: 'r1' }
    ),
    amount: 'KES 1,433',
    note: "US$11 at today's rate",
    terms: 'Paid one month at a time.',
    hint: /^Pay by mobile money on a secure hosted checkout\. You pay one month at a time and nothing renews by itself: .* By card, in US dollars, the plan renews every month until you cancel\.$/,
    post: 'KES 912',
    postNote: "US$7 at today's rate",
  },
  {
    name: 'Germany: card in USD, about the euro amount',
    body: plans(usd, usdPost, '€10', '€6.5'),
    amount: 'US$11',
    note: 'about €10',
    terms: 'Renews monthly until you cancel.',
    hint: card,
    post: 'US$7',
    postNote: 'about €6.5',
  },
  {
    name: 'United States, an unknown country or no rate: US dollars only',
    body: plans(usd, usdPost),
    amount: 'US$11',
    note: '',
    terms: 'Renews monthly until you cancel.',
    hint: card,
    post: 'US$7',
    postNote: '',
  },
  {
    name: 'an API from before day rates (a local price without one): card in US dollars',
    body: plans(
      { amount_minor: 142900, currency: 'KES', display: 'KES 1,429', methods: ['mobile_money'] },
      { amount_minor: 91900, currency: 'KES', display: 'KES 919', methods: ['mobile_money'] }
    ),
    amount: 'US$11',
    note: '',
    terms: 'Renews monthly until you cancel.',
    hint: card,
    post: 'US$7',
    postNote: '',
  },
];

for (const tc of cases) {
  test(`local prices: ${tc.name}`, async ({ page }) => {
    await mockBackends(page);
    let answer = () => {};
    const held = new Promise<void>((done) => (answer = done));
    await page.route(`${API}/matching/billing/plans`, async (r) => {
      await held;
      await r.fulfill({ status: 200, headers: { 'access-control-allow-origin': '*' }, json: tc.body });
    });
    await page.goto('/pricing/');
    const starter = page.locator('article[data-plan="starter"]');
    const feature = starter.locator('ul');
    await expect(starter.locator('[data-role="amount"]')).toHaveText('US$11');
    await page.evaluate(() => document.fonts.ready);
    const before = await feature.evaluate((el) => (el as HTMLElement).offsetTop);
    answer();
    await expect(starter.locator('[data-role="amount"]')).toHaveText(tc.amount);
    await expect(starter.locator('[data-role="about"]')).toHaveText(tc.note);
    await expect(starter.locator('[data-role="terms"]')).toHaveText(tc.terms);
    await expect(page.locator('#pricing-provider-hint')).toHaveText(tc.hint);
    // Nothing in the card moved when the prices arrived.
    expect(await feature.evaluate((el) => (el as HTMLElement).offsetTop)).toBe(before);

    await page.goto('/pricing/employers/');
    const post = page.locator('article[data-plan="post_14d"]');
    await expect(post.locator('[data-role="amount"]')).toHaveText(tc.post);
    await expect(post.locator('[data-role="about"]')).toHaveText(tc.postNote);
  });
}

test('local prices: without an answer the US dollar prices stay', async ({ page }) => {
  await mockBackends(page);
  await page.route(`${API}/matching/billing/plans`, (r) => r.fulfill({ status: 503, body: '' }));
  await page.goto('/pricing/');
  const starter = page.locator('article[data-plan="starter"]');
  await expect(starter.locator('[data-role="amount"]')).toHaveText('US$11');
  await expect(starter.locator('[data-role="about"]')).toHaveText('');
});
