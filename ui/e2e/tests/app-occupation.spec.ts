import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';

// Seekers in informal work are first-class on the CV screens: without a CV,
// "My work" comes first and the CV is optional; preferences ask what fits
// the work (years, a licence…) instead of office fields.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const driver = () =>
  candidateState({
    cvPresent: false,
    portfolio: { photos: [], work: [], links: [] },
    profileFields: {
      target_job_title: 'Driver',
      preferred_countries: ['KE'],
      preferred_locations: ['Kisumu'],
      work_details: { years: '3to5' },
    },
  });

test('a driver without a CV: My work first, CV optional, plain preferences', async ({ page }) => {
  const state = driver();
  await signIn(page, state, '/dashboard/#cv');
  const sections = page.getByRole('navigation', { name: 'CV sections' }).getByRole('button');
  await expect(sections.first()).toHaveText('My work');
  await expect(sections.nth(1)).toHaveText('CV (optional)');
  await expect(page.getByTestId('portfolio-tab')).toBeVisible();
  await expect(page.getByText(/ATS report/)).toHaveCount(0);

  await page.getByRole('button', { name: 'Preferences', exact: true }).click();
  await expect(page.getByTestId('work-preferences')).toBeVisible();
  // The match questions themselves (the kinds & filters panel below is separate).
  await expect(page.getByTestId('work-preferences').getByText(/Salary|time ?zones|sponsorship/i)).toHaveCount(0);
  await expect(page.getByText('Salary min')).toHaveCount(0);
  await expect(page.getByLabel('How long have you done this work?')).toHaveValue('3to5');
  await page.getByLabel('Do you have a driving licence?').selectOption('yes');
  await page.getByRole('button', { name: 'Save match preferences' }).click();
  await expect.poll(() => state.posts['/me/profile-fields']?.length ?? 0).toBeGreaterThan(0);
  expect(state.posts['/me/profile-fields']!.at(-1)).toMatchObject({
    work_details: { years: '3to5', driving_licence: 'yes' },
  });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
    page.viewportSize()!.width
  );
});

test('office work keeps the CV first and the full preferences', async ({ page }) => {
  const state = candidateState({
    cvPresent: true,
    portfolio: { photos: [], work: [], links: [] },
    profileFields: { target_job_title: 'Accountant', preferred_countries: ['KE'] },
  });
  await signIn(page, state, '/dashboard/#cv');
  const sections = page.getByRole('navigation', { name: 'CV sections' }).getByRole('button');
  await expect(sections.first()).toHaveText('Details');
  await page.getByRole('button', { name: 'Preferences', exact: true }).click();
  await expect(page.getByText('Salary min')).toBeVisible();
});

// Screenshots for review (not baselines): OCCUPATION_SHOTS=<dir>.
test.describe('screenshots', () => {
  test.skip(!process.env.OCCUPATION_SHOTS, 'set OCCUPATION_SHOTS=<dir> to capture');
  for (const scheme of ['light', 'dark'] as const) {
    test(`driver CV screens (${scheme})`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const tag = `${info.project.name === 'mobile' ? 'phone' : 'desktop'}-${scheme}`;
      const dir = process.env.OCCUPATION_SHOTS!;
      await signIn(page, driver(), '/dashboard/#cv');
      await expect(page.getByTestId('portfolio-tab')).toBeVisible();
      await page.screenshot({ path: `${dir}/${tag}-1-my-work-first.png`, fullPage: true });
      await page.getByRole('button', { name: 'Preferences', exact: true }).click();
      await expect(page.getByTestId('work-preferences')).toBeVisible();
      await page.screenshot({ path: `${dir}/${tag}-2-work-preferences.png`, fullPage: true });
    });
  }
});
