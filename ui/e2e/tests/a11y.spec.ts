import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '../support/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, MISSING_SLUG, SCHOLARSHIP_SLUG } from '../fixtures/data.mjs';

// Accessibility gate: zero serious or critical axe violations (WCAG 2.2 A/AA
// rules) on the key pages, at both widths and in both themes, because the
// phone layout and dark palette each have their own failure modes.
const PAGES = [
  '/?force=1',
  '/jobs/',
  `/jobs/${JOBS[0].slug}/`,
  `/jobs/${MISSING_SLUG}/`,
  '/search/?q=nurse',
  '/search/?q=zzqxqzzqx',
  '/search/?country=KE',
  '/categories/',
  '/categories/programming/',
  '/scholarships/',
  `/scholarships/${SCHOLARSHIP_SLUG}/`,
  '/tenders/',
  '/l/ke/',
  '/pricing/',
  '/faq/',
  '/refunds/',
  '/no-such-page/',
];

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`${scheme} mode`, () => {
    test.use({ colorScheme: scheme });

    for (const path of PAGES) {
      test(`${path}: no serious or critical violations`, async ({ page }) => {
        await mockBackends(page);
        await page.goto(path);
        await page.waitForLoadState('networkidle');
        const results = await new AxeBuilder({ page })
          .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
          .analyze();
        const blocking = results.violations
          .filter((v) => v.impact === 'serious' || v.impact === 'critical')
          .flatMap((v) =>
            v.nodes.map((n) => `${v.id}: ${n.target.join(' ')} ${n.failureSummary?.split('\n')[1] ?? ''}`)
          );
        expect(blocking).toEqual([]);
      });
    }

    test('phone menu open: no violations', async ({ page, viewport }) => {
      test.skip((viewport?.width ?? 0) >= 1024, 'phone menu only');
      await mockBackends(page);
      await page.goto('/jobs/');
      await page.getByRole('button', { name: 'Menu' }).click();
      const results = await new AxeBuilder({ page }).include('#site-header').analyze();
      expect(results.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical')).toEqual([]);
    });
  });
}
