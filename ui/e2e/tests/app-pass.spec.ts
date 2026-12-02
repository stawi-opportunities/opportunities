import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// One-month passes (PR 259): no auto-renewal, "Access until", the next month
// can be bought in the last 7 days, renew links from the reminder emails, and
// "cancel" only stops reminders. Works with the old (renews_at) shape too.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const PAY = 'https://pay.example.test';

async function stubPay(page: Page) {
  await page.route(`${PAY}/**`, (r) =>
    r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Pay</title><h1>Checkout (stub)</h1>' })
  );
}

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

for (const legacy of [false, true]) {
  test(`20 days left: access date shown, no "Buy next month" yet${legacy ? ' (old backend shape)' : ''}`, async ({ page }) => {
    const state = candidateState({ subscription: 'active', plan: 'starter', passDaysLeft: 20, legacyPassShape: legacy });
    await signIn(page, state, '/dashboard/#billing');
    await expect(page.getByTestId('access-until')).toContainText(/Access until .*\d{4}/);
    await expect(page.getByText('Passes do not renew on their own')).toBeVisible();
    await expect(page.getByTestId('buy-next-month')).toHaveCount(0);
    await expect(page.getByText(/Renews on|Next billing/)).toHaveCount(0);
  });
}

test('last week of a pass: "Buy next month" opens checkout, for Starter (the only plan offered)', async ({ page }) => {
  const state = candidateState({
    subscription: 'active',
    plan: 'managed',
    passDaysLeft: 3,
    checkout: { redirect_url: `${PAY}/checkout/next` },
  });
  await signIn(page, state, '/dashboard/#billing');
  await stubPay(page);
  await page.getByTestId('buy-next-month').click();
  await page.waitForURL(`${PAY}/checkout/next`);
  // A holder of the retired Managed plan renews as Starter.
  expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'starter' })]);
});

test('renew link from the email opens checkout once, then leaves the URL clean', async ({ page }) => {
  const state = candidateState({ subscription: 'none', plan: null, checkout: { redirect_url: `${PAY}/checkout/renew` } });
  await signIn(page, state, '/dashboard/?renew=starter#billing');
  await stubPay(page);
  await page.waitForURL(`${PAY}/checkout/renew`);
  expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'starter' })]);
  await page.goBack();
  await expect(page).toHaveURL(/\/dashboard\/#billing$/);
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  expect(state.posts['/billing/checkout']).toHaveLength(1);
});

test('renew link early in a pass explains when the next month opens; no checkout', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', passDaysLeft: 20 });
  await signIn(page, state, '/dashboard/?renew=starter#billing');
  await expect(page.getByRole('status').filter({ hasText: 'opens for purchase in its last week' })).toBeVisible();
  expect(state.posts['/billing/checkout']).toBeUndefined();
  await expect(page).toHaveURL(/\/dashboard\/#billing$/);
});

test('"Stop reminders" says access continues and nothing is charged', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', passDaysLeft: 12 });
  await signIn(page, state, '/dashboard/#billing');
  await page.getByRole('tabpanel').getByRole('button', { name: 'Stop reminders' }).click();
  const dialog = page.getByRole('dialog', { name: 'Stop reminders' });
  await dialog.getByRole('radio', { name: 'Just taking a break' }).check();
  await dialog.getByRole('button', { name: /continue/i }).click();
  await expect(dialog.getByText(/does not renew and you will not be charged again/)).toBeVisible();
  await dialog.getByRole('button', { name: 'Stop reminders' }).click();
  await expect(dialog.getByRole('heading', { name: 'Reminders stopped' })).toBeVisible();
  await expect(dialog.getByText(/Your access continues until .*\d{4}/)).toBeVisible();
  expect(state.posts['/billing/cancel']).toHaveLength(1);
});
