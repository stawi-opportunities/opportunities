import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS } from '../fixtures/data.mjs';

// The audit's WCAG AA failures: colour contrast (signup band, grey dates,
// green-on-green chips) and job-row links whose aria-label hid their visible
// text. Both themes, because dark mode has its own palette.
const PAGES = ['/?force=1', '/jobs/', `/jobs/${JOBS[0].slug}/`, '/search/?country=KE', '/pricing/', '/l/ke/'];

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`${scheme} mode`, () => {
    test.use({ colorScheme: scheme });
    test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'contrast does not depend on width');

    for (const path of PAGES) {
      test(`${path}: no contrast or label/name violations`, async ({ page }) => {
        await mockBackends(page);
        await page.goto(path);
        await page.waitForLoadState('networkidle');
        const results = await new AxeBuilder({ page })
          .withRules(['color-contrast', 'label-content-name-mismatch', 'link-name', 'button-name'])
          .analyze();
        const summary = results.violations.flatMap((v) =>
          v.nodes.map((n) => `${v.id}: ${n.target.join(' ')} ${n.failureSummary?.split('\n')[1] ?? ''}`)
        );
        expect(summary).toEqual([]);
      });
    }
  });
}
