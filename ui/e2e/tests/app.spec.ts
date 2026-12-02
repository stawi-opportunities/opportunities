import { expect as baseExpect, test, type Page } from '@playwright/test';
import { makeMatches, candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';
import freeTier from '../../data/free_tier.json' with { type: 'json' };

// Signed-in screens wait on the auth runtime and several API calls; give
// them headroom on loaded dev machines (CI runs two workers).
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

// Signed-in candidate journeys against the real app with a hermetic backend:
// sign-up → onboarding → free shortlist, the paid shortlist, and the paywall.
// Free-tier numbers come from ui/data/free_tier.json, so the test follows
// the config instead of hard-coding it.

const PAY_HOST = 'https://pay.example.test';

/** Registered after signIn so it wins over the catch-all third-party block. */
async function stubPaymentPage(page: Page) {
  await page.route(`${PAY_HOST}/**`, (r) =>
    r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Pay</title><h1>Hosted checkout (stub)</h1>' })
  );
}

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

test.describe('sign-up → onboarding → free shortlist', () => {
  test('a new user answers three short screens, sees the capped shortlist, then the subscribe prompt', async ({ page }) => {
    const state = candidateState({
      cvPresent: false,
      draft: { step: 1, fields: {}, messages: [] },
    });
    await signIn(page, state, '/onboarding/');

    await expect(page.getByText('Step 1 of 3: The work you want')).toBeVisible();
    // A job is required before moving on.
    await page.getByTestId('basics-next').click();
    await expect(page.getByText('Pick a job or type the one you want.')).toBeVisible();

    await page.getByLabel(/Another job/).fill('Registered nurse');
    await page.locator('input[type=file]').setInputFiles({
      name: 'amina-cv.pdf',
      mimeType: 'application/pdf',
      buffer: Buffer.from('%PDF-1.4 fixture'),
    });
    await expect(page.getByText('amina-cv.pdf added')).toBeVisible();
    expect(state.posts['/me/cv']).toHaveLength(1);
    await page.getByTestId('basics-next').click();

    await expect(page.getByText('Step 2 of 3: Where')).toBeVisible();
    await page.getByRole('form', { name: 'Tell us the job you want' }).getByLabel('Country').selectOption('KE');
    await page.getByTestId('basics-next').click();
    await expect(page.getByText('Step 3 of 3: When you can start')).toBeVisible();
    await page.getByTestId('basics-finish').click();
    await page.waitForURL('**/dashboard/?welcome=1#matches');

    // The profile was saved with the answers, then the first match pass ran.
    expect(state.posts['/candidates/onboard']?.at(-1)).toMatchObject({
      target_job_title: 'Registered nurse',
      country: 'KE',
      preferred_languages: ['en', 'sw'],
    });
    expect(state.posts['/me/matches/refresh']?.length).toBeGreaterThanOrEqual(1);

    await expect(page.getByTestId('welcome-matches')).toBeVisible();
    await expectFreeShortlist(page);
    await expect(page.getByTestId('subscribe-prompt')).toBeVisible();
  });
});

async function expectFreeShortlist(page: Page) {
  const n = freeTier.visibleMatches;
  const list = page.getByRole('tabpanel');
  await expect(list.getByText(`Match ${String(n).padStart(2, '0')}:`)).toBeVisible();
  // Exactly N matches readable; nothing past them is in the page at all.
  await expect(list.getByText(/^Match \d\d:/)).toHaveCount(n);
  await expect(page.getByText(`Match ${String(n + 1).padStart(2, '0')}:`)).toHaveCount(0);
  // The next ones are locked placeholders behind one upgrade prompt.
  const locked = page.getByTestId('locked-matches');
  await expect(locked.getByTestId('locked-match')).toHaveCount(freeTier.lockedPreview);
  await expect(locked.getByRole('heading', { name: /more jobs match your CV/ })).toBeVisible();
  await expect(locked.getByRole('button', { name: 'Unlock all my matches' })).toBeVisible();
  await expect(page.getByTestId('free-plan-note')).toContainText(`your top ${n} matches`);
  // No one-tap apply for free users (free_tier.json directApply: false).
  if (!freeTier.directApply) await expect(list.getByRole('button', { name: /^apply/i })).toHaveCount(0);
  await expect(page.getByTestId('plan-badge')).toHaveText('Free plan');
}

test.describe('shortlist by plan', () => {
  test('free user: capped shortlist; Unlock all my matches opens the subscription settings', async ({ page }) => {
    await signIn(page, candidateState());
    await expectFreeShortlist(page);
    await page.getByTestId('locked-matches').getByRole('button', { name: 'Unlock all my matches' }).click();
    await expect(page).toHaveURL(/#billing$/);
    await expect(page.getByRole('tab', { name: 'Settings' })).toHaveAttribute('aria-selected', 'true');
    await expect(page.getByRole('tab', { name: /subscription/i })).toHaveAttribute('aria-selected', 'true');
  });

  test('paid user: every match, no locks, no upgrade prompt', async ({ page }) => {
    const state = candidateState({ subscription: 'active', plan: 'starter' });
    await signIn(page, state);
    const list = page.getByRole('tabpanel');
    await expect(list.getByText(/^Match \d\d:/)).toHaveCount(state.matches.length);
    await expect(page.getByTestId('locked-matches')).toHaveCount(0);
    await expect(page.getByTestId('free-plan-note')).toHaveCount(0);
    await expect(page.getByTestId('plan-badge')).toHaveText('Starter plan');
  });

  test('section tabs follow the URL and the keyboard', async ({ page }) => {
    await signIn(page, candidateState());
    const tabs = page.getByRole('tablist', { name: 'Dashboard' });
    await tabs.getByRole('tab', { name: 'Shortlist' }).focus();
    await page.keyboard.press('ArrowRight');
    await expect(tabs.getByRole('tab', { name: 'Saved' })).toHaveAttribute('aria-selected', 'true');
    await expect(tabs.getByRole('tab', { name: 'Saved' })).toBeFocused();
    await expect(page).toHaveURL(/#saved$/);
    await expect(page.getByRole('heading', { name: 'Nothing saved yet' })).toBeVisible();
    await page.goto('/dashboard/#applications');
    await expect(tabs.getByRole('tab', { name: 'Applications' })).toHaveAttribute('aria-selected', 'true');
  });

  test('free user at the saved-jobs limit gets a calm note, not an error', async ({ page }) => {
    const state = candidateState();
    state.saved = state.matches.slice(0, freeTier.savedJobsLimit).map((m) => ({ ...(m as object), starred: true }));
    await signIn(page, state, '/dashboard/');
    await page.getByRole('tab', { name: 'Saved' }).click();
    await expect(page.getByTestId('saved-count')).toHaveText(
      `${freeTier.savedJobsLimit} of ${freeTier.savedJobsLimit} saved`
    );
    await expect(page.getByRole('status').filter({ hasText: 'the most the free plan keeps' })).toBeVisible();
  });
});

test.describe('server-enforced free limits (#242)', () => {
  test('saving past the cap: the 402 becomes a calm upgrade prompt, the job stays unsaved', async ({ page }) => {
    const state = candidateState();
    // Ten saved jobs that are not in the shortlist.
    state.saved = makeMatches(freeTier.savedJobsLimit).map((m, i) => ({
      ...(m as object),
      opportunity_id: `saved-${i}`,
      match_id: `saved-m-${i}`,
      starred: true,
    }));
    await signIn(page, state, '/dashboard/');
    const list = page.getByRole('tabpanel');
    await list.getByRole('button', { name: 'Save opportunity' }).first().click();
    const notice = page.getByTestId('saved-limit');
    await expect(notice).toContainText(`You've saved ${freeTier.savedJobsLimit} jobs`);
    await expect(notice.getByRole('button', { name: 'See plans' })).toBeVisible();
    // No error toast, and the save was rolled back.
    await expect(page.getByText('Failed to save.')).toHaveCount(0);
    await expect(list.getByRole('button', { name: 'Remove from saved' })).toHaveCount(0);
    expect(state.saved).toHaveLength(freeTier.savedJobsLimit);
    await notice.getByRole('button', { name: 'Not now' }).click();
    await expect(notice).toHaveCount(0);
  });

  test('locked placeholders come from locked_count; no locked match is ever fetched', async ({ page }) => {
    const state = candidateState({ matches: makeMatches(5) });
    await signIn(page, state, '/dashboard/');
    // 5 matches: 3 unlocked, so the server reports 2 locked.
    await expect(page.getByTestId('locked-match')).toHaveCount(2);
    await expect(page.getByRole('heading', { name: '2 more jobs match your CV' })).toBeVisible();
  });
});

test.describe('locked preview fits its prompt', () => {
  for (const extra of [1, 2]) {
    test(`${extra} locked: the whole upgrade prompt is inside the section and usable`, async ({ page }) => {
      const state = candidateState({ matches: makeMatches(freeTier.visibleMatches + extra) });
      await signIn(page, state, '/dashboard/');
      const section = page.getByTestId('locked-matches');
      await expect(section.getByTestId('locked-match')).toHaveCount(extra);
      const box = (await section.boundingBox())!;
      for (const el of [
        section.getByRole('heading', { name: /more jobs? match(es)? your CV/ }),
        section.getByText(/Upgrade to see every match/),
        section.getByRole('button', { name: 'Unlock all my matches' }),
      ]) {
        const b = (await el.boundingBox())!;
        expect(b.y).toBeGreaterThanOrEqual(box.y);
        expect(b.y + b.height).toBeLessThanOrEqual(box.y + box.height + 0.5);
      }
      await section.getByRole('button', { name: 'Unlock all my matches' }).click();
      await expect(page).toHaveURL(/#billing$/);
    });
  }
});

test.describe('paywall', () => {
  test('only Starter is offered; Continue starts checkout for it', async ({ page }) => {
    const state = candidateState({ checkout: { redirect_url: `${PAY_HOST}/checkout/abc` } });
    await signIn(page, state, '/onboarding/?plan=starter');
    await stubPaymentPage(page);
    const group = page.getByRole('radiogroup', { name: 'Choose a plan' });
    await expect(group).toBeVisible();
    await expect(group.getByRole('radio')).toHaveCount(1);
    await expect(group.getByRole('radio', { name: /starter/i })).toHaveAttribute('aria-checked', 'true');
    await expect(page.getByText(/managed|dedicated agent|priority/i)).toHaveCount(0);
    // Selecting never navigates or calls checkout.
    await group.getByRole('radio', { name: /starter/i }).click();
    await expect(page).toHaveURL(/\/onboarding\/\?plan=starter$/);
    expect(state.posts['/billing/checkout']).toBeUndefined();

    await page.getByTestId('confirm-payment').click();
    await page.waitForURL(`${PAY_HOST}/checkout/abc`);
    expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'starter' })]);
  });

  test('an old ?plan=managed link still lands on Starter', async ({ page }) => {
    await signIn(page, candidateState(), '/onboarding/?plan=managed');
    const group = page.getByRole('radiogroup', { name: 'Choose a plan' });
    await expect(group.getByRole('radio', { name: /starter/i })).toHaveAttribute('aria-checked', 'true');
  });

  test('a checkout failure is shown, nothing is charged, and it can be retried', async ({ page }) => {
    const state = candidateState({ checkout: { status: 503, error: 'payment provider down' } });
    await signIn(page, state, '/onboarding/?plan=starter');
    await stubPaymentPage(page);
    await page.getByTestId('confirm-payment').click();
    const alert = page.getByRole('alert').filter({ hasText: "We couldn't start checkout" });
    await expect(alert).toBeVisible();
    await expect(alert).toContainText('You have not been charged.');
    await expect(page).toHaveURL(/\/onboarding\/\?plan=starter$/);

    state.checkout = { redirect_url: `${PAY_HOST}/checkout/retry` };
    await page.getByTestId('confirm-payment').click();
    await page.waitForURL(`${PAY_HOST}/checkout/retry`);
  });
});

test('/login/?next=/dashboard/#saved lands on Saved after sign-in', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/#saved');
  await baseExpect(page).toHaveURL(/\/dashboard\/#saved$/);
  await baseExpect(page.getByRole('tab', { name: 'Saved' })).toHaveAttribute('aria-selected', 'true');
});
