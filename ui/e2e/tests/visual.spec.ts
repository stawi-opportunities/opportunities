import { expect, test } from '@playwright/test';
import { mockBackends, visitFrom } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, MISSING_SLUG, NOW, SCHOLARSHIP_SLUG } from '../fixtures/data.mjs';

// Visual regression for the key public pages at 390 and 1440 (the two
// projects), light and dark. Runs only inside the pinned Playwright image
// (`make ui-visual`, CI "visual" job) so fonts and antialiasing are identical
// everywhere; update baselines with `make ui-visual-update` and review the
// diff images in the PR.
export const VISUAL_PAGES: Record<string, string> = {
  // The country is fixed: the page is the visitor's own (and E2E_SEED its pick).
  home: '/?force=1&country=US',
  jobs: '/jobs/',
  'job-detail': `/jobs/${JOBS[0].slug}/`,
  'job-missing': `/jobs/${MISSING_SLUG}/`,
  search: '/search/?q=nurse',
  'search-empty': '/search/?q=zzqxqzzqx',
  categories: '/categories/',
  category: '/categories/programming/',
  scholarships: '/scholarships/',
  'scholarship-detail': `/scholarships/${SCHOLARSHIP_SLUG}/`,
  'tenders-empty': '/tenders/',
  country: '/l/ke/',
  pricing: '/pricing/',
  'pricing-employers': '/pricing/employers/',
  faq: '/faq/',
  'not-found': '/no-such-page/',
  'jobs-unknown-country': '/jobs/',
};

test.skip(!process.env.VISUAL, 'visual regression runs in the pinned image: make ui-visual');

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`${scheme}`, () => {
    test.use({ colorScheme: scheme });
    for (const [name, path] of Object.entries(VISUAL_PAGES)) {
      test(`${name}`, async ({ page }) => {
        await page.clock.setFixedTime(new Date(NOW));
        await mockBackends(page);
        // Not wherever this machine is. XX is Cloudflare's "unknown".
        await visitFrom(page, name.endsWith('unknown-country') ? 'XX' : 'KE');
        await page.goto(path);
        await page.waitForLoadState('networkidle');
        await page.evaluate(() => document.fonts.ready);
        // Nothing may push the page wider than the phone (a full-page shot would hide it).
        const vw = page.viewportSize()?.width ?? 0;
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(vw);
        await expect(page).toHaveScreenshot(`${name}--${scheme}.png`, { fullPage: true });
      });
    }
  });
}
