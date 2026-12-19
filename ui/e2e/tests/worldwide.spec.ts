import { expect as baseExpect, test, type Page } from '@playwright/test';
import { islandReady, mockBackends, visitFrom } from '../support/mock';
import { candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { HOME_JOBS, NOW } from '../fixtures/data.mjs';

// A visitor from any country gets the same product, starting from where they
// are: their country leads the job list and onboarding, a phone number is
// typed the way they write it, and they reach the employer's page. The
// country comes from the edge (CF-IPCountry), sent here as a header.

const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const PLACES = [
  { cc: 'US', name: 'United States', town: 'Chicago', phone: '(415) 555-2671', full: '+14155552671', language: '' },
  { cc: 'IN', name: 'India', town: 'Pune', phone: '98765 43210', full: '+919876543210', language: 'Hindi' },
  { cc: 'BR', name: 'Brazil', town: 'Recife', phone: '(81) 91234-5678', full: '+5581912345678', language: 'Portuguese' },
  { cc: 'DE', name: 'Germany', town: 'Leipzig', phone: '0171 2345678', full: '+491712345678', language: 'German' },
  { cc: 'KE', name: 'Kenya', town: 'Nairobi', phone: '0712 345 678', full: '+254712345678', language: 'Kiswahili' },
] as const;

const newSeeker = () =>
  candidateState({
    cvPresent: false,
    onboarding: { complete: false, missing: ['target_job_title', 'country'] },
    draft: { step: 1, fields: {}, messages: [] },
  });

/** The no-CV path up to the country question. */
async function toCountry(page: Page) {
  await page.getByRole('button', { name: /No, I don’t have a CV/ }).click();
  await page.getByRole('button', { name: /^Cook/ }).click();
  await page.getByTestId('simple-next').click();
  await page.getByRole('button', { name: /3 to 5 years/ }).click();
}

for (const { cc, name, town, phone, full, language } of PLACES) {
  test.describe(`a visitor in ${name}`, () => {
    test('first visit: a job at home leads the list, through to the employer', async ({ page, context }) => {
      await mockBackends(page);
      await visitFrom(page, cc);
      await page.goto('/jobs/');
      await islandReady(page, 'mount-listing');
      await expect(page.locator('#mount-listing')).toHaveAttribute('data-near', cc);
      const first = page.locator('#mount-listing a:has([data-testid="job-row-title"])').first();
      const home = HOME_JOBS.find((j: { country: string }) => j.country === cc);
      if (home) await expect(first).toHaveAttribute('href', new RegExp(`^/jobs/${home.slug}/`));

      const employer = /jobs\.example\.com|brightermonday\.co\.ke/;
      await context.route(employer, (r) =>
        r.fulfill({ contentType: 'text/html', body: '<h1>Employer listing (stub)</h1>' })
      );
      // The job page is rendered on the fixture clock; the list on the real one.
      await page.clock.setFixedTime(new Date(NOW));
      await first.click();
      await islandReady(page, 'mount-job-detail');
      await expect(page.locator('#mount-job-detail')).toContainText(town);
      const apply = page.getByTestId('apply-button').filter({ visible: true });
      const [popup] = await Promise.all([page.waitForEvent('popup'), apply.click()]);
      await popup.waitForURL(employer);
    });

    test('onboarding without a CV starts from their country', async ({ page }) => {
      const state = newSeeker();
      await signIn(page, state, '/dashboard/', '/onboarding/');
      await visitFrom(page, cc);
      await page.reload();
      await toCountry(page);
      const choices = page.getByTestId('country-choices').getByRole('button');
      await expect(choices.first()).toContainText(name);
      await choices.first().click();
      await page.getByLabel('Town or area').fill(town);
      await page.getByTestId('simple-next').click();
      // The country's language is offered, not assumed.
      const tap = page.getByRole('button', { name: language || 'Spanish', exact: true });
      await expect(tap).toHaveAttribute('aria-pressed', 'false');
      if (language) await tap.click();
      await page.getByTestId('simple-next').click();
      await expect(page.getByLabel('Country of this number')).toHaveValue(cc);
      await page.getByLabel('Phone number').fill(phone);
      await expect(page.getByTestId('full-phone')).toContainText(`(${name})`);
      await page.getByTestId('simple-finish').click();
      await expect(page.getByTestId('plan-comparison')).toBeVisible();
      const key = Object.keys(state.posts).find((p) => p.endsWith('/candidates/onboard'))!;
      expect(state.posts[key]![0]).toMatchObject({ country: cc, town, phone: full, phone_country: cc });
      expect((state.posts[key]![0] as { preferred_languages: string[] }).preferred_languages).toHaveLength(language ? 1 : 0);
    });
  });
}

test('a number is never sent unread: without the number plans it must be typed in full', async ({ page }) => {
  const state = newSeeker();
  let blocked = true;
  await page.route(/\/assets\/phone-[^/]+\.js/, (r) => (blocked ? r.abort() : r.fallback()));
  await signIn(page, state, '/dashboard/', '/onboarding/');
  await visitFrom(page, 'DE');
  await page.reload();
  await toCountry(page);
  await page.getByTestId('country-choices').getByRole('button').first().click();
  await page.getByTestId('simple-skip').click();
  await page.getByTestId('simple-skip').click();
  await page.getByLabel('Phone number').fill('0712345678');
  await page.getByTestId('simple-finish').click();
  await expect(page.getByTestId('simple-error')).toContainText('could not check this number');
  expect(Object.keys(state.posts).some((p) => p.endsWith('/candidates/onboard'))).toBe(false);
  // The connection is back: the number is read, and its country questioned.
  blocked = false;
  await page.getByTestId('simple-finish').click();
  await expect(page.getByTestId('full-phone')).toContainText('(Germany)');
  await expect(page.getByTestId('confirm-phone-country')).toBeVisible();
  await page.getByLabel('Country of this number').selectOption('KE');
  await expect(page.getByTestId('full-phone')).toContainText('+254 712 345678 (Kenya)');
  await page.getByTestId('simple-finish').click();
  await expect(page.getByTestId('plan-comparison')).toBeVisible();
  const key = Object.keys(state.posts).find((p) => p.endsWith('/candidates/onboard'))!;
  expect(state.posts[key]![0]).toMatchObject({ phone: '+254712345678', phone_country: 'KE' });
});

test('a visitor whose country is unknown searches for it by name', async ({ page }) => {
  await signIn(page, newSeeker(), '/dashboard/', '/onboarding/');
  await page.route('**/visitor.json', (r) => r.fulfill({ json: { country: '' } }));
  await page.reload();
  await toCountry(page);
  await page.getByLabel('Search countries').fill('port');
  await page.getByRole('button', { name: 'Portugal' }).click();
  await page.getByTestId('simple-next').click();
  await expect(page.getByLabel('Town or area')).toBeVisible();
});

test('the edge tells a page its visitor country, never shared between visitors', async ({ request }) => {
  for (const [header, country] of [
    ['DE', 'DE'],
    ['XX', ''],
    ['T1', ''],
  ]) {
    const res = await request.get('/visitor.json', { headers: { 'cf-ipcountry': header! } });
    expect(res.status()).toBe(200);
    expect(res.headers()['cache-control']).toMatch(/^private/);
    expect(await res.json()).toEqual({ country });
  }
});
