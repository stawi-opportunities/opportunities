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

const heading = (page: Page, name: string) => page.getByRole('heading', { name });

/** The no-CV path: "No CV", then one plain question per screen. */
async function answerMinimum(page: Page) {
  await expect(heading(page, 'Do you have a CV?')).toBeVisible();
  await page.getByRole('button', { name: /No, I don’t have a CV/ }).click();
  await expect(heading(page, 'What work do you do?')).toBeVisible();
  await page.getByRole('button', { name: /^Security guard/ }).click();
  await page.getByRole('button', { name: /^Cook/ }).click();
  await page.getByTestId('simple-next').click();
  await page.getByRole('button', { name: /3 to 5 years/ }).click();
  await page.getByRole('button', { name: /Kenya/ }).click();
  await page.getByLabel('Town or area').fill('Kisumu');
  await page.getByTestId('simple-next').click();
  await page.getByRole('button', { name: 'Kiswahili' }).click();
  await page.getByTestId('simple-next').click();
  await expect(heading(page, 'Can we reach you on your phone?')).toBeVisible();
  await page.getByLabel('Phone number').fill('+254 700 111222');
  await page.getByLabel('Send me new jobs on WhatsApp').check();
  await page.getByTestId('simple-finish').click();
}

test('new user: sign-in lands on onboarding, not the dashboard', async ({ page }) => {
  const state = newSeeker();
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await expect(heading(page, 'Do you have a CV?')).toBeVisible();
});

test('320 px: every onboarding screen fits a small phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await signIn(page, newSeeker(), '/dashboard/', '/onboarding/');
  const fits = async () =>
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  await expect(heading(page, 'Do you have a CV?')).toBeVisible();
  await fits();
  await page.getByRole('button', { name: /No, I don’t have a CV/ }).click();
  await expect(heading(page, 'What work do you do?')).toBeVisible();
  await fits();
  await page.getByRole('button', { name: /^Motorbike rider/ }).click();
  await page.getByTestId('simple-next').click();
  for (const [q, a] of [
    ['How long have you done this work?', /1 to 2 years/],
    ['Do you have a driving licence?', /^Yes/],
    ['Do you have your own motorbike?', /^Yes/],
  ] as const) {
    await expect(heading(page, q)).toBeVisible();
    await fits();
    await page.getByRole('button', { name: a }).click();
  }
  await expect(heading(page, 'Which country do you want to work in?')).toBeVisible();
  await fits();
  // Another country: found by name, then Next.
  await page.getByRole('button', { name: /Another country/ }).click();
  await fits();
  await page.getByLabel('Search countries').fill('tanz');
  await page.getByRole('button', { name: 'Tanzania' }).click();
  await page.getByTestId('simple-next').click();
  await expect(heading(page, 'Which town or area?')).toBeVisible();
  await fits();
  await page.getByTestId('simple-skip').click();
  await expect(heading(page, 'Which languages can you work in?')).toBeVisible();
  await fits();
  await page.getByTestId('simple-skip').click();
  await expect(heading(page, 'Can we reach you on your phone?')).toBeVisible();
  await fits();
  await page.getByTestId('simple-finish').click();
  await expect(page.getByTestId('plan-comparison')).toBeVisible();
  await fits();
});

test('onboarded user: sign-in lands on the app', async ({ page }) => {
  await signIn(page, candidateState({ onboarding: { ...DONE } }), '/dashboard/');
  // Free seekers land on the search-first dashboard.
  await expect(page.getByRole('heading', { name: 'Find jobs' })).toBeVisible();
});

test('returning user who abandoned onboarding is sent back, answers kept', async ({ page }) => {
  const state = candidateState({
    cvPresent: false,
    onboarding: { complete: false, missing: ['country'] },
    draft: { step: 1, fields: { target_job_title: 'Cook', job_types: ['Cook'] }, messages: [] },
  });
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await expect(heading(page, 'What work do you do?')).toBeVisible();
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
  // Free seekers land on the search-first dashboard.
  await expect(page.getByRole('heading', { name: 'Find jobs' })).toBeVisible();
});

test('a backend without the onboarding verdict never forces onboarding', async ({ page }) => {
  const state = newSeeker();
  state.onboarding = undefined;
  await signIn(page, state, '/dashboard/');
  // Free seekers land on the search-first dashboard.
  await expect(page.getByRole('heading', { name: 'Find jobs' })).toBeVisible();
});

test('without a CV: simple questions → the two plans side by side → subscribe', async ({ page }) => {
  const state = newSeeker();
  state.checkout = { redirect_url: `${PAY_HOST}/checkout/abc` };
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await answerMinimum(page);
  // The plans show once the answers are saved and the first match pass ran.
  await expect(page.getByTestId('plan-comparison')).toBeVisible();

  expect(state.posts['/candidates/onboard']?.at(-1)).toMatchObject({
    target_job_title: 'Security guard',
    job_types: ['Security guard', 'Cook'],
    country: 'KE',
    town: 'Kisumu',
    preferred_languages: ['sw'],
    phone: '+254700111222',
    phone_country: 'KE',
    whatsapp_alerts: true,
    work_details: { years: '3to5' },
    experience_level: '',
  });
  expect(state.posts['/me/cv']).toBeUndefined();
  expect(state.posts['/me/matches/refresh']?.length).toBeGreaterThanOrEqual(1);

  // The end of onboarding: Starter and Managed side by side, one tap to pay.
  const plans = page.getByTestId('plan-comparison');
  await expect(plans).toBeVisible();
  await expect(plans.getByTestId('plan-free')).toBeVisible();
  await expect(plans.getByRole('heading', { name: 'Starter' })).toBeVisible();
  await expect(plans.getByRole('heading', { name: 'Managed' })).toBeVisible();
  await page.route(`${PAY_HOST}/**`, (r) =>
    r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>Pay</title><h1>Checkout</h1>' })
  );
  await page.getByTestId('subscribe-starter').click();
  await page.waitForURL(`${PAY_HOST}/checkout/abc`);
  expect(state.posts['/billing/checkout']).toEqual([expect.objectContaining({ plan_id: 'starter' })]);
});

test('with a CV: upload, confirm what was read, add only the missing country', async ({ page }) => {
  const state = newSeeker();
  state.cvUploadProfileFields = {
    target_job_title: 'Registered Nurse',
    experience_level: 'mid',
    years_experience: 4,
    languages: ['English', 'Kiswahili'],
    strong_skills: ['Triage', 'Wound care'],
    education_history: [{ degree: 'Diploma', field: 'Nursing', school: 'KMTC Kisumu' }],
  };
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await page.getByRole('button', { name: /Yes, I have a CV/ }).click();
  await expect(heading(page, 'Upload your CV')).toBeVisible();
  await page.locator('input[type=file]').setInputFiles({
    name: 'amina-cv.pdf',
    mimeType: 'application/pdf',
    buffer: Buffer.from('%PDF-1.4 fixture'),
  });
  await expect(heading(page, 'Check your answers and add what is missing')).toBeVisible();
  await expect(page.getByLabel(/The job you want/)).toHaveValue('Registered Nurse');
  await expect(page.getByTestId('cv-found')).toContainText('Diploma, Nursing, KMTC Kisumu');
  await page.getByLabel(/Country you want to work in/).selectOption('KE');
  await page.getByTestId('cv-confirm').click();
  await expect(page.getByTestId('plan-comparison')).toBeVisible();
  expect(state.posts['/me/cv']).toHaveLength(1);
  expect(state.posts['/candidates/onboard']?.at(-1)).toMatchObject({
    target_job_title: 'Registered Nurse',
    experience_level: 'mid',
    country: 'KE',
    preferred_languages: ['en', 'sw'],
  });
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

// Screenshots for review (not baselines): ONBOARDING_SHOTS=<dir> captures
// both paths, light and dark, on a phone (mobile project) and a desktop
// (desktop project).
test.describe('screenshots', () => {
  test.skip(!process.env.ONBOARDING_SHOTS, 'set ONBOARDING_SHOTS=<dir> to capture');

  for (const scheme of ['light', 'dark'] as const) {
    test(`capture the simple path (${scheme})`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const dir = process.env.ONBOARDING_SHOTS!;
      const tag = `${info.project.name === 'mobile' ? 'phone' : 'desktop'}-${scheme}`;
      const shot = (name: string) => page.screenshot({ path: `${dir}/${tag}-${name}.png`, fullPage: true });

      const simple = newSeeker();
      await signIn(page, simple, '/dashboard/', '/onboarding/');
      await expect(heading(page, 'Do you have a CV?')).toBeVisible();
      await shot('01-cv-question');
      await page.getByRole('button', { name: /No, I don’t have a CV/ }).click();
      await page.getByRole('button', { name: /^House help/ }).click();
      await shot('02-simple-job');
      await page.getByTestId('simple-next').click();
      await shot('03-simple-years');
      await page.getByRole('button', { name: /3 to 5 years/ }).click();
      await shot('04-simple-live-in');
      await page.getByRole('button', { name: /Yes, I can live in/ }).click();
      await shot('05-simple-country');
      await page.getByRole('button', { name: /Kenya/ }).click();
      await page.getByTestId('simple-skip').click();
      await shot('06-simple-languages');
      await page.getByTestId('simple-skip').click();
      await shot('06-simple-phone');
      await page.getByTestId('simple-finish').click();
      await expect(page.getByTestId('plan-comparison')).toBeVisible();
      await page.waitForLoadState('networkidle');
      await shot('07-plans');
    });

    test(`capture the CV path (${scheme})`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const dir = process.env.ONBOARDING_SHOTS!;
      const tag = `${info.project.name === 'mobile' ? 'phone' : 'desktop'}-${scheme}`;
      const shot = (name: string) => page.screenshot({ path: `${dir}/${tag}-${name}.png`, fullPage: true });
      const cv = newSeeker();
      cv.cvUploadProfileFields = {
        target_job_title: 'Registered Nurse',
        experience_level: 'mid',
        years_experience: 4,
        languages: ['English', 'Kiswahili'],
        strong_skills: ['Triage', 'Wound care', 'IV therapy'],
        education_history: [{ degree: 'Diploma', field: 'Nursing', school: 'KMTC Kisumu' }],
      };
      await signIn(page, cv, '/dashboard/', '/onboarding/');
      await page.getByRole('button', { name: /Yes, I have a CV/ }).click();
      await shot('08-cv-upload');
      await page.locator('input[type=file]').setInputFiles({
        name: 'amina-cv.pdf',
        mimeType: 'application/pdf',
        buffer: Buffer.from('%PDF-1.4 fixture'),
      });
      await expect(page.getByTestId('cv-review')).toBeVisible();
      await shot('09-cv-review');
    });
  }
});
