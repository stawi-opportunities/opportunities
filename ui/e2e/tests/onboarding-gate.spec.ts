import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';
import freeTier from '../../data/free_tier.json' with { type: 'json' };

// The onboarding gate: a signed-in seeker the server reports as not
// onboarded (GET /me/subscription onboarding.complete === false) answers the
// onboarding minimum before the app, with or without a CV; afterwards they
// see their first matches and then the subscription prompt.

const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const PAY_HOST = 'https://pay.example.test';
const NEW = { complete: false, missing: ['target_job_title', 'country'] };
const DONE = { complete: true, missing: [] };

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

/** A brand-new seeker: no CV, no answers, not onboarded. */
const newSeeker = () =>
  candidateState({
    cvPresent: false,
    onboarding: { ...NEW },
    draft: { step: 1, fields: {}, messages: [] },
  });

async function answerMinimum(page: Page) {
  await expect(page.getByText('What work are you looking for?')).toBeVisible();
  await page.getByRole('button', { name: /^Security guard/ }).click();
  await page.getByRole('button', { name: /^Cook/ }).click();
  await page.getByTestId('basics-next').click();
  await page.getByRole('form', { name: 'Tell us the job you want' }).getByLabel('Country').selectOption('KE');
  await page.getByLabel(/Town or area/).fill('Kisumu');
  await page.getByTestId('basics-next').click();
  await expect(page.getByText('When can you start?')).toBeVisible();
  await page.getByLabel(/Phone number/).fill('+254 700 111222');
  await page.getByLabel('Send me new jobs on WhatsApp').check();
  await page.getByTestId('basics-finish').click();
}

test('new user: sign-in lands on onboarding, not the dashboard', async ({ page }) => {
  const state = newSeeker();
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await expect(page.getByText('Step 1 of 3: The work you want')).toBeVisible();
});

test('320 px: every onboarding screen fits a small phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await signIn(page, newSeeker(), '/dashboard/', '/onboarding/');
  const fits = async () =>
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  await expect(page.getByText('What work are you looking for?')).toBeVisible();
  await fits();
  await page.getByRole('button', { name: /^Construction worker/ }).click();
  await page.getByTestId('basics-next').click();
  await expect(page.getByText('Where do you want to work?')).toBeVisible();
  await fits();
  await page.getByRole('form', { name: 'Tell us the job you want' }).getByLabel('Country').selectOption('TZ');
  await page.getByTestId('basics-next').click();
  await expect(page.getByText('When can you start?')).toBeVisible();
  await fits();
});

test('onboarded user: sign-in lands on the app', async ({ page }) => {
  await signIn(page, candidateState({ onboarding: { ...DONE } }), '/dashboard/');
  await expect(page.getByRole('heading', { name: 'Your shortlist' })).toBeVisible();
});

test('returning user who abandoned onboarding is sent back, answers kept', async ({ page }) => {
  const state = candidateState({
    cvPresent: false,
    onboarding: { complete: false, missing: ['country'] },
    draft: { step: 1, fields: { target_job_title: 'Cook', job_types: ['Cook'] }, messages: [] },
  });
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await expect(page.getByRole('button', { name: /^Cook/ })).toHaveAttribute('aria-pressed', 'true');
  // Opening the dashboard directly while incomplete also lands on onboarding.
  await page.goto('/dashboard/#saved');
  await page.waitForURL((u) => u.pathname === '/onboarding/');
});

test('incomplete user may still open Settings and the subscription tab', async ({ page }) => {
  await signIn(page, newSeeker(), '/dashboard/#settings');
  await expect(page.getByRole('tab', { name: 'Settings' })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByTestId('finish-onboarding')).toBeVisible();
  await page.getByTestId('finish-onboarding').getByRole('link', { name: 'Finish setting up' }).click();
  await page.waitForURL((u) => u.pathname === '/onboarding/');
});

test('the check failing shows a retry, never a redirect loop or lock-out', async ({ page }) => {
  const state = newSeeker();
  state.onboarding = { ...DONE };
  state.subscriptionFailures = 100;
  await signIn(page, state, '/dashboard/');
  await expect(page.getByText("We couldn't check your plan")).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/$/);
  state.subscriptionFailures = 0;
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('heading', { name: 'Your shortlist' })).toBeVisible();
});

test('a backend without the onboarding verdict never forces onboarding', async ({ page }) => {
  const state = newSeeker();
  state.onboarding = undefined;
  await signIn(page, state, '/dashboard/');
  await expect(page.getByRole('heading', { name: 'Your shortlist' })).toBeVisible();
});

test('without a CV: onboarding → first matches → subscribe', async ({ page }) => {
  const state = newSeeker();
  state.checkout = { redirect_url: `${PAY_HOST}/checkout/abc` };
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await answerMinimum(page);
  await page.waitForURL('**/dashboard/?welcome=1#matches');

  expect(state.posts['/candidates/onboard']?.at(-1)).toMatchObject({
    target_job_title: 'Security guard',
    job_types: ['Security guard', 'Cook'],
    country: 'KE',
    town: 'Kisumu',
    preferred_languages: ['en', 'sw'],
    phone: '+254 700 111222',
    whatsapp_alerts: true,
  });
  expect(state.posts['/me/cv']).toBeUndefined();
  expect(state.posts['/me/matches/refresh']?.length).toBeGreaterThanOrEqual(1);

  // First matches (free tier: top N in full), no "upload your CV" wall…
  await expect(page.getByTestId('welcome-matches')).toBeVisible();
  const list = page.getByRole('tabpanel');
  await expect(list.getByText(/^Match \d\d:/)).toHaveCount(freeTier.visibleMatches);
  await expect(page.getByText('Add your CV to get scored matches')).toHaveCount(0);
  // …then the subscription step, which opens hosted checkout for the catalog plan.
  const prompt = page.getByTestId('subscribe-prompt');
  await expect(prompt).toBeVisible();
  await page.route(`${PAY_HOST}/**`, (r) =>
    r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Pay</title><h1>Checkout</h1>' })
  );
  await prompt.getByTestId('subscribe-now').click();
  await page.waitForURL(`${PAY_HOST}/checkout/abc`);
  expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'starter' })]);
});

test('paid user created before onboarding existed answers once, then goes straight to matches', async ({
  page,
}) => {
  const state = newSeeker();
  state.subscription = 'active';
  state.plan = 'starter';
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await answerMinimum(page);
  await page.waitForURL('**/dashboard/?welcome=1#matches');
  await expect(page.getByRole('tabpanel').getByText(/^Match \d\d:/)).toHaveCount(state.matches.length);
  await expect(page.getByTestId('subscribe-prompt')).toHaveCount(0);
});

// Mobile screenshots for review (not baselines): ONBOARDING_SHOTS=<dir>.
test.describe('screenshots', () => {
  test.skip(!process.env.ONBOARDING_SHOTS, 'set ONBOARDING_SHOTS=<dir> to capture');
  test.use({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, isMobile: true, hasTouch: true });

  test('capture the flow at 390px', async ({ page }, info) => {
    test.skip(info.project.name !== 'mobile', 'mobile project only');
    const dir = process.env.ONBOARDING_SHOTS!;
    const shot = (name: string) => page.screenshot({ path: `${dir}/onboarding-${name}.png`, fullPage: true });
    const state = newSeeker();
    await signIn(page, state, '/dashboard/', '/onboarding/');
    await expect(page.getByText('What work are you looking for?')).toBeVisible();
    await shot('1-job');
    await page.getByRole('button', { name: /^House help/ }).click();
    await page.getByRole('button', { name: /^Cook/ }).click();
    await shot('1-job-picked');
    await page.getByTestId('basics-next').click();
    await page.getByRole('form', { name: 'Tell us the job you want' }).getByLabel('Country').selectOption('KE');
    await page.getByLabel(/Town or area/).fill('Kisumu');
    await shot('2-where');
    await page.getByTestId('basics-next').click();
    await page.getByLabel(/Phone number/).fill('+254 700 111222');
    await page.getByLabel('Send me new jobs on WhatsApp').check();
    await shot('3-when');
    await page.getByTestId('basics-finish').click();
    await page.waitForURL('**/dashboard/?welcome=1#matches');
    await expect(page.getByTestId('subscribe-prompt')).toBeVisible();
    await page.waitForLoadState('networkidle');
    await shot('4-first-matches');
    await page.getByTestId('subscribe-prompt').scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${dir}/onboarding-5-subscribe.png` });
  });
});
