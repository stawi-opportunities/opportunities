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

test.describe('sign-up → onboarding → free dashboard', () => {
  test('a new user answers simple questions and lands on the plan', async ({ page }) => {
    const state = candidateState({
      cvPresent: false,
      draft: { step: 1, fields: {}, messages: [] },
    });
    await signIn(page, state, '/onboarding/');

    await page.getByRole('button', { name: /No, I don’t have a CV/ }).click();
    // A job is required before moving on.
    await page.getByTestId('simple-next').click();
    await expect(page.getByTestId('simple-error')).toContainText('Tap the work you do');
    await page.getByTestId('other-job').click();
    await page.getByLabel('Type the work you do').fill('Registered nurse');
    await page.getByTestId('simple-next').click();
    await page.getByRole('button', { name: /More than 5 years/ }).click();
    await page.getByRole('button', { name: /Kenya/ }).click();
    await page.getByTestId('simple-skip').click();
    await page.getByTestId('simple-skip').click();
    await page.getByTestId('simple-finish').click();

    // The profile was saved with the answers, then the first match pass ran.
    await expect(page.getByTestId('plan-comparison')).toBeVisible();
    expect(state.posts['/candidates/onboard']?.at(-1)).toMatchObject({
      target_job_title: 'Registered nurse',
      country: 'KE',
      preferred_languages: [],
      work_details: { years: 'gt5' },
    });
    expect(state.posts['/me/matches/refresh']?.length).toBeGreaterThanOrEqual(1);

  });
});

/**
 * A free seeker's home: their top matches with the fit reason, locked
 * placeholders for the rest (no titles or reasons), and the subscribe
 * prompt. No on-demand Find new matches action (the server runs no free
 * refresh/rematch).
 */
async function expectFreeShortlist(page: Page) {
  await expect(page.getByRole('heading', { name: 'Your shortlist' })).toBeVisible();
  await expect(page.getByTestId('free-plan-note')).toContainText(
    `your top ${freeTier.visibleMatches} ${freeTier.visibleMatches === 1 ? 'match' : 'matches'}`
  );
  await expect(page.getByTestId('subscribe-prompt')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Find new matches' })).toHaveCount(0);
  await expect(page.getByTestId('plan-badge')).toHaveText('Free plan');
}

test.describe('shortlist by plan', () => {
  test('free user: top matches with fit reasons, locked placeholders, subscribe prompt', async ({ page }) => {
    const state = candidateState({
      matchSummary: { matches: 12, strong: 4 },
      profileFields: { target_job_title: 'Registered nurse', preferred_locations: ['Nairobi'] },
    });
    await signIn(page, state);
    await expectFreeShortlist(page);
    const list = page.getByRole('tabpanel');
    await expect(list.getByText(/^Match \d\d:/)).toHaveCount(
      Math.min(state.matches.length, freeTier.visibleMatches)
    );
    await expect(list.getByTestId('why-matched').first()).toContainText('Matches your experience as');
    const locked = page.getByTestId('locked-matches');
    await expect(locked.locator('li')).toHaveCount(
      Math.min(state.matches.length - freeTier.visibleMatches, freeTier.lockedPreview)
    );
    await expect(locked).not.toContainText(/Match \d\d:|Matches your/);
  });

  test('free user with no matches: Search jobs action, no refresh', async ({ page }) => {
    await signIn(page, candidateState({ matches: [], matchSummary: { matches: 0, strong: 0 } }));
    await expect(page.getByRole('heading', { name: 'No matches yet' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Find new matches' })).toHaveCount(0);
    await expect(
      page.getByRole('tabpanel').getByRole('link', { name: 'Search jobs' })
    ).toHaveAttribute('href', '/jobs/');
    await expect(page.getByTestId('subscribe-prompt')).toBeVisible();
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
  test('saving past the cap on a job page: the 402 becomes a calm note, the job stays unsaved', async ({ page }) => {
    const state = candidateState();
    state.saved = makeMatches(freeTier.savedJobsLimit).map((m, i) => ({
      ...(m as object),
      opportunity_id: `saved-${i}`,
      match_id: `saved-m-${i}`,
      starred: true,
    }));
    await signIn(page, state, '/dashboard/');
    await page.goto('/jobs/registered-nurse-at-aga-khan-hospital-1a2b3c4d/');
    await page.getByRole('button', { name: 'Save', exact: true }).first().click();
    await expect(page.getByText(`You've saved ${freeTier.savedJobsLimit} jobs, the free plan's limit`)).toBeVisible();
    expect(state.saved).toHaveLength(freeTier.savedJobsLimit);
  });
});

test.describe('paywall', () => {
  test('exactly Starter and Managed are offered; choosing one starts its checkout', async ({ page }) => {
    const state = candidateState({ checkout: { redirect_url: `${PAY_HOST}/checkout/abc` } });
    await signIn(page, state, '/onboarding/?plan=starter');
    await stubPaymentPage(page);
    const plans = page.getByTestId('plan-comparison');
    await expect(plans).toBeVisible();
    await expect(plans.locator('[data-plan]')).toHaveCount(2);
    await expect(plans.locator('[data-plan="starter"]')).toContainText('US$11');
    await expect(plans.locator('[data-plan="managed"]')).toContainText('US$97');
    // What the team does on the buyer's behalf is said where they choose it.
    await expect(plans.locator('[data-plan="managed"]').getByTestId('purchase-note')).toBeVisible();
    await expect(plans.getByTestId('plan-free')).toBeVisible();
    expect(state.posts['/billing/checkout']).toBeUndefined();

    await page.getByTestId('subscribe-managed').click();
    await page.waitForURL(`${PAY_HOST}/checkout/abc`);
    expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'managed' })]);
  });

  test('a checkout for another amount than the page shows is refused, then paid knowingly', async ({ page }) => {
    const state = candidateState({
      checkout: { redirect_url: `${PAY_HOST}/checkout/old`, amount_minor: 1000, currency: 'USD' },
    });
    await signIn(page, state, '/onboarding/?plan=starter');
    await stubPaymentPage(page);
    await page.getByTestId('subscribe-starter').click();
    await expect(page.getByRole('alert').filter({ hasText: 'The price is US$10, not the US$11 shown here.' })).toBeVisible();
    await page.getByTestId('subscribe-starter').click();
    await page.waitForURL(`${PAY_HOST}/checkout/old`);
  });

  test('a checkout failure is shown, says where to check, and can be retried', async ({ page }) => {
    const state = candidateState({ checkout: { status: 503, error: 'payment provider down' } });
    await signIn(page, state, '/onboarding/?plan=starter');
    await stubPaymentPage(page);
    await page.getByTestId('subscribe-starter').click();
    const alert = page.getByRole('alert').filter({ hasText: "We couldn't start checkout" });
    await expect(alert).toBeVisible();
    await expect(alert).toContainText('Check your phone or your dashboard before trying again.');
    await expect(page).toHaveURL(/\/onboarding\/\?plan=starter$/);

    state.checkout = { redirect_url: `${PAY_HOST}/checkout/retry` };
    await page.getByTestId('subscribe-starter').click();
    await page.waitForURL(`${PAY_HOST}/checkout/retry`);
  });
});

test('/login/?next=/dashboard/#saved lands on Saved after sign-in', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/#saved');
  await baseExpect(page).toHaveURL(/\/dashboard\/#saved$/);
  await baseExpect(page.getByRole('tab', { name: 'Saved' })).toHaveAttribute('aria-selected', 'true');
});

// Screenshots for review (not baselines): FREE_DASHBOARD_SHOTS=<dir>.
test.describe('free dashboard screenshots', () => {
  test.skip(!process.env.FREE_DASHBOARD_SHOTS, 'set FREE_DASHBOARD_SHOTS=<dir> to capture');
  for (const scheme of ['light', 'dark'] as const) {
    test(`free dashboard (${scheme})`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const tag = `${info.project.name === 'mobile' ? 'phone' : 'desktop'}-${scheme}`;
      const state = candidateState({
        matchSummary: { matches: 12, strong: 4 },
        profileFields: { target_job_title: 'Cook', preferred_locations: ['Kisumu'] },
      });
      await signIn(page, state, '/dashboard/?welcome=1#matches');
      await expect(page.getByTestId('free-plan-note')).toBeVisible();
      await page.waitForLoadState('networkidle');
      await page.screenshot({ path: `${process.env.FREE_DASHBOARD_SHOTS}/${tag}-free-dashboard.png`, fullPage: true });
    });
  }
});
