import { expect, test, type Page } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { hireBackend } from '../support/hire';
import { mockAdminApi } from '../support/admin';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// Visual regression for Hire and admin at 390 and 1440, light and dark.
// Same rules as visual.spec.ts: pinned Playwright image only (make ui-visual).
test.skip(!process.env.VISUAL, 'visual regression runs in the pinned image: make ui-visual');

const SEED = {
  jobs: [
    { id: 'job_1', title: 'Accounts Assistant', description: 'Keep the books for a growing dairy co-operative in Nakuru.', location: 'Nakuru', status: 'open', visibility: 'published', opportunity_id: 'job_1' },
    { id: 'job_2', title: 'Field Sales Officer', description: '', location: 'Kisumu', status: 'open', visibility: 'private' },
  ],
  apps: [
    { id: 'app_1', job_id: 'job_1', profile_id: 'prof_amina_odhiambo', stage: 'screen', source: 'stawi_match', status: 'active', summary: 'Five years in bookkeeping with QuickBooks and Sage.' },
    { id: 'app_2', job_id: 'job_1', profile_id: 'prof_brian_kiptoo', stage: 'applied', source: 'apply_form', status: 'active', cover_note: 'I kept the books for a 40-member savings group for three years.', consent_at: '2026-11-28T09:00:00Z' },
  ],
};

async function hire(page: Page) {
  await page.clock.setFixedTime(new Date(NOW));
  await mockBackends(page);
  await mockIdp(page);
  await hireBackend(structuredClone(SEED)).install(page);
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
}

async function shot(page: Page, name: string) {
  await page.waitForLoadState('networkidle');
  await page.evaluate(() => document.fonts.ready);
  await expect(page).toHaveScreenshot(`${name}.png`, { fullPage: true });
}

for (const scheme of ['light', 'dark'] as const) {
  test.describe(scheme, () => {
    test.use({ colorScheme: scheme });

    test('hire-landing', async ({ page }) => {
      await page.clock.setFixedTime(new Date(NOW));
      await mockBackends(page);
      await page.goto('/ats/');
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
      await shot(page, `hire-landing--${scheme}`);
    });

    for (const [name, path] of [
      ['hire-today', '/ats/'],
      ['hire-jobs', '/ats/jobs/'],
      ['hire-pipeline', '/ats/pipeline/?job=job_1'],
    ] as const) {
      test(name, async ({ page }) => {
        await hire(page);
        await page.goto(path);
        await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
        await shot(page, `${name}--${scheme}`);
      });
    }

    test('hire-reject-dialog', async ({ page }) => {
      await hire(page);
      await page.goto('/ats/pipeline/?job=job_1');
      await page.getByTestId('candidate').first().getByRole('button', { name: 'Reject' }).click();
      await expect(page.getByRole('dialog')).toBeVisible();
      await page.waitForLoadState('networkidle');
      await expect(page).toHaveScreenshot(`hire-reject-dialog--${scheme}.png`);
    });

    test('admin-home', async ({ page }) => {
      await page.clock.setFixedTime(new Date(NOW));
      await mockBackends(page);
      await mockIdp(page, { roles: ['admin'] });
      await mockAdminApi(page);
      await page.goto('/admin/');
      await page.getByRole('button', { name: 'Sign in' }).click();
      await page.waitForResponse((r) => r.url().endsWith('/oauth2/token'));
      await page.waitForFunction(() => !/[?&]code=/.test(location.search) || document.querySelector('h1'));
      await page.goto('/admin/');
      await expect(page.getByText('Recently seen jobs')).toBeVisible();
      // Times render in the runner's zone; mask them.
      await page.waitForLoadState('networkidle');
      await page.evaluate(() => document.fonts.ready);
      await expect(page).toHaveScreenshot(`admin-home--${scheme}.png`, { fullPage: true, mask: [page.locator('td:nth-child(4)')] });
    });

    test('admin-signed-out', async ({ page }) => {
      await mockBackends(page);
      await page.goto('/admin/');
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
      await shot(page, `admin-signed-out--${scheme}`);
    });
  });
}
