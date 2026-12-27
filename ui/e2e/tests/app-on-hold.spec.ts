import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// A monthly plan on hold while a card dispute (chargeback) is open: the
// dashboard explains it, offers no checkout, and lets the payer stop the
// renewal billing keeps charging to the disputed card.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

test('plan on hold: explanation, no checkout, and "Cancel renewal" stops the renewal', async ({ page }) => {
  const state = candidateState({ subscription: 'suspended', plan: 'starter', passDaysLeft: 12 });
  await signIn(page, state, '/dashboard/#billing');

  const panel = page.getByTestId('plan-on-hold');
  await expect(panel.getByRole('heading', { name: 'Your plan is on hold' })).toBeVisible();
  await expect(panel.getByText(/still renews on your card/)).toBeVisible();
  await expect(page.getByRole('button', { name: /checkout|finish setting up|choose a plan/i })).toHaveCount(0);

  await panel.getByTestId('on-hold-cancel-renewal').click();
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('radio').first().check();
  await dialog.getByRole('button', { name: /continue/i }).click();
  await dialog.getByRole('button', { name: /cancel renewal/i }).click();
  expect(state.posts['/billing/cancel']).toHaveLength(1);
  await dialog.getByRole('button', { name: /close|done|back/i }).first().click();

  await expect(panel.getByText('Your plan will not renew.')).toBeVisible();
  await expect(panel.getByTestId('on-hold-cancel-renewal')).toHaveCount(0);
  expect(state.posts['/billing/checkout']).toBeUndefined();
});
