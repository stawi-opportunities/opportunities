import { expect, test, type Page, type Route } from '@playwright/test';
import { API, mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { hireBackend } from '../support/hire';
import { WORK_PHOTO } from '../support/session';

// Hire: "Their work" on a pipeline card shows what an applicant who applied
// (consent_at) chose to show: photos, past work, links. Anything that means
// "not here yet" reads as one quiet line; nothing else on the card breaks.
test.use({ viewport: { width: 360, height: 740 } });

const photoUrl = (id: string, v: string) => `${API}/matching/portfolio/photos/${id}/${v}?exp=9999999999&sig=${'cd'.repeat(16)}`;

const SEED = {
  jobs: [
    { id: 'job_1', title: 'Head Cook', description: 'Cook for 60 guests.', location: 'Naivasha', status: 'open', visibility: 'published', opportunity_id: 'job_1', employer_name: 'Lakeside Lodge' },
  ],
  apps: [
    { id: 'app_1', job_id: 'job_1', profile_id: 'prof_amina_odhiambo', stage: 'screen', source: 'stawi_match', status: 'active', summary: 'Five years in hotel kitchens.' },
    { id: 'app_2', job_id: 'job_1', profile_id: 'prof_brian_kiptoo', stage: 'applied', source: 'apply_form', status: 'active', cover_note: 'I cook for big groups.', consent_at: '2026-11-28T09:00:00Z' },
  ],
  portfolios: {
    app_2: {
      photos: [
        { id: 'ph1', caption: 'Pilau for a wedding of 200', url: photoUrl('ph1', 'full'), thumb_url: photoUrl('ph1', 'thumb'), width: 320, height: 240 },
        { id: 'ph2', caption: '', url: photoUrl('ph2', 'full'), thumb_url: photoUrl('ph2', 'thumb'), width: 320, height: 240 },
      ],
      work: [{ title: 'Cook', where: 'Naivasha Hotel', when: '2019 to 2022', description: 'Breakfast and lunch for 40 guests.' }],
      links: [{ url: 'https://www.tiktok.com/@chef_brian', label: 'My cooking videos' }],
    },
  },
};

async function signIn(page: Page, seed: Parameters<typeof hireBackend>[0]) {
  await mockBackends(page);
  await mockIdp(page);
  const backend = hireBackend(structuredClone(seed));
  await backend.install(page);
  // The signed photo URLs point at matching; serve a real JPEG.
  await page.route(`${API}/matching/portfolio/photos/**`, (r: Route) =>
    r.fulfill({ status: 200, headers: { 'content-type': 'image/jpeg', 'access-control-allow-origin': '*' }, body: WORK_PHOTO })
  );
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  await page.goto('/ats/pipeline/?job=job_1');
  await expect(page.getByTestId('candidate')).toHaveCount(2);
  return backend;
}

const card = (page: Page, name: string) => page.getByTestId('candidate').filter({ hasText: name });

async function expectNoHorizontalScroll(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
}

test('a consented applicant: photos (tap to enlarge), past work and links', async ({ page }) => {
  const backend = await signIn(page, SEED);
  // Only the application with consent offers it.
  await expect(card(page, 'Amina Odhiambo').getByRole('button', { name: 'Their work' })).toHaveCount(0);
  await card(page, 'Brian Kiptoo').getByRole('button', { name: 'Their work' }).click();

  const dialog = page.getByRole('dialog', { name: 'Their work: Brian Kiptoo' });
  await expect(dialog).toBeVisible();
  expect(backend.calls.find((c) => c.method === 'GetApplicantPortfolio')?.body).toEqual({ application_id: 'app_2' });

  const imgs = dialog.locator('img');
  await expect(imgs).toHaveCount(2);
  for (const img of await imgs.all()) {
    await expect(img).toHaveClass(/\bph-no-capture\b/);
    await expect(img.locator('xpath=..')).toHaveClass(/\bph-no-capture\b/);
    await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBeGreaterThan(0);
  }
  await expect(dialog.getByAltText('Pilau for a wedding of 200')).toHaveAttribute('src', /\/thumb\?/);
  await expect(dialog.getByAltText('Work photo 2')).toBeVisible();

  await expect(dialog.getByText('Cook', { exact: true })).toBeVisible();
  await expect(dialog.getByText('Naivasha Hotel · 2019 to 2022')).toBeVisible();
  await expect(dialog.getByText('Breakfast and lunch for 40 guests.')).toBeVisible();
  // The real host is shown next to the free-text label.
  const link = dialog.getByRole('link', { name: 'My cooking videos (www.tiktok.com)', exact: true });
  await expect(link).toHaveAttribute('href', 'https://www.tiktok.com/@chef_brian');
  await expect(link).toHaveAttribute('rel', 'nofollow noopener noreferrer');
  await expect(link).toHaveAttribute('target', '_blank');
  await expectNoHorizontalScroll(page);

  // Tap to enlarge: the full-size URL, then back to the grid.
  await dialog.getByRole('button', { name: /^Open photo 1/ }).click();
  const big = dialog.getByRole('img', { name: 'Pilau for a wedding of 200' });
  await expect(big).toHaveAttribute('src', /\/full\?/);
  await expect(big).toHaveClass(/\bph-no-capture\b/);
  await dialog.getByRole('button', { name: 'Back to all photos' }).click();
  await expect(dialog.locator('img')).toHaveCount(2);
  await expectNoHorizontalScroll(page);

  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
});

test('an applicant who added nothing yet', async ({ page }) => {
  await signIn(page, { ...SEED, portfolios: {} });
  await card(page, 'Brian Kiptoo').getByRole('button', { name: 'Their work' }).click();
  await expect(page.getByRole('dialog').getByText('They have not added any work yet.')).toBeVisible();
});

for (const err of [
  { code: 'unimplemented', status: 501 },
  { code: 'unavailable', status: 503 },
  { code: 'failed_precondition', status: 400 },
  { code: 'not_found', status: 404 },
]) {
  test(`${err.code} reads as a quiet "not available yet"`, async ({ page }) => {
    await signIn(page, { ...SEED, portfolioError: err });
    await card(page, 'Brian Kiptoo').getByRole('button', { name: 'Their work' }).click();
    const dialog = page.getByRole('dialog', { name: 'Their work: Brian Kiptoo' });
    await expect(dialog.getByText('Their work is not available yet.')).toBeVisible();
    await expect(dialog.getByRole('alert')).toHaveCount(0);
    await page.keyboard.press('Escape');
    // The rest of the card still works.
    await expect(card(page, 'Brian Kiptoo').getByRole('button', { name: 'Move to Screen' })).toBeEnabled();
  });
}

test('an unexpected failure offers a retry', async ({ page }) => {
  await signIn(page, { ...SEED, portfolioError: { code: 'internal', status: 500 } });
  await card(page, 'Brian Kiptoo').getByRole('button', { name: 'Their work' }).click();
  const dialog = page.getByRole('dialog', { name: 'Their work: Brian Kiptoo' });
  await expect(dialog.getByRole('alert')).toContainText('We could not load their work.');
  await expect(dialog.getByRole('button', { name: 'Try again' })).toBeVisible();
});
