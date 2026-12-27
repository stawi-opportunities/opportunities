import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '../support/test';
import { mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, MISSING_SLUG, NOW, SCHOLARSHIP_SLUG } from '../fixtures/data.mjs';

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

// Pin the browser to the fixture clock: job pages are rendered on it
// (E2E_NOW), and without it every fixture listing reads as closed (and its
// row is dimmed) once its deadline passes in real time.
test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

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

// Label in name (WCAG 2.5.3): a link's accessible name holds the text it
// shows, so voice control users can say what they see. axe ships the rule
// as experimental, so it is asked for by name. Job rows were named by the
// title alone while showing the employer, place and date too.
for (const path of ['/jobs/', '/search/?q=nurse', '/l/ke/']) {
  test(`${path}: link names contain their visible text`, async ({ page }) => {
    await mockBackends(page);
    await page.goto(path);
    await page.waitForLoadState('networkidle');
    await expect(page.getByTestId('job-row-title').first()).toBeVisible();
    const results = await new AxeBuilder({ page }).withRules(['label-content-name-mismatch']).analyze();
    expect(results.violations.flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')}`))).toEqual([]);
  });
}
