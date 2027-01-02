import AxeBuilder from '@axe-core/playwright';
import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, signIn, type CandidateState } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// Signed-in screens wait on the auth runtime and several API calls; give
// them headroom on loaded dev machines (CI runs two workers).
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

// Accessibility gate for the signed-in candidate app: zero serious or
// critical axe violations, at 390 and 1440 (projects), light and dark.
const SCREENS: { name: string; next: string; state: () => CandidateState; ready: (p: Page) => Promise<void> }[] = [
  {
    name: 'dashboard (free)',
    next: '/dashboard/',
    state: () => candidateState(),
    ready: (p) => expect(p.getByTestId('free-plan-note')).toBeVisible(),
  },
  {
    name: 'dashboard (paid)',
    next: '/dashboard/',
    state: () => candidateState({ subscription: 'active', plan: 'starter' }),
    ready: (p) => expect(p.getByText(/^Match 12:/)).toBeVisible(),
  },
  {
    name: 'dashboard (paid, match feedback with a hidden match)',
    next: '/dashboard/',
    state: () => candidateState({ subscription: 'active', plan: 'starter', feedback: {} }),
    ready: async (p) => {
      await p.getByRole('button', { name: /^Not for me: Match 01:/ }).click();
      await expect(p.getByTestId('not-for-me-reasons')).toBeVisible();
    },
  },
  {
    name: 'dashboard (paid, location nudge shown)',
    next: '/dashboard/',
    state: () => candidateState({ subscription: 'active', plan: 'starter', feedback: {}, nudge: ['DE'] }),
    ready: (p) => expect(p.getByTestId('location-nudge')).toBeVisible(),
  },
  {
    name: 'saved (free, at limit)',
    next: '/dashboard/',
    state: () => {
      const s = candidateState();
      s.saved = s.matches.slice(0, 10).map((m) => ({ ...(m as object), starred: true }));
      return s;
    },
    ready: async (p) => {
      await p.getByRole('tab', { name: 'Saved' }).click();
      await expect(p.getByTestId('saved-count')).toBeVisible();
    },
  },
  {
    name: 'CV preferences, informal work (driver, no CV)',
    next: '/dashboard/#cv',
    state: () =>
      candidateState({
        cvPresent: false,
        portfolio: { photos: [], work: [], links: [] },
        profileFields: { target_job_title: 'Driver', preferred_countries: ['KE'], work_details: { years: '3to5' } },
      }),
    ready: async (p) => {
      await p.getByRole('button', { name: 'Preferences', exact: true }).click();
      await expect(p.getByTestId('work-preferences')).toBeVisible();
    },
  },
  {
    name: 'CV, My work (photos, past work, links)',
    next: '/dashboard/#cv',
    state: () =>
      candidateState({
        subscription: 'active',
        plan: 'starter',
        portfolio: {
          photos: [{ id: 'ph-a', caption: 'Braids for a wedding', width: 320, height: 240 }],
          work: [{ title: 'Cook', where: 'Naivasha', when: '2019 to 2022', description: 'Breakfast for 40 guests.' }],
          links: [{ url: 'https://instagram.com/mama_salon', label: 'My salon page' }],
        },
      }),
    ready: async (p) => {
      await p.getByRole('button', { name: 'My work', exact: true }).click();
      await expect(p.getByTestId('portfolio-tab')).toBeVisible();
    },
  },
  {
    name: 'settings, Privacy & data (delete confirm open)',
    next: '/dashboard/#settings',
    state: () => candidateState(),
    ready: async (p) => {
      await p.getByRole('tab', { name: 'Privacy & data' }).click();
      await p.getByRole('button', { name: 'Delete my account' }).click();
      await expect(p.getByRole('region', { name: 'Delete your account?' })).toBeVisible();
    },
  },
  {
    name: 'onboarding step 1',
    next: '/onboarding/',
    state: () => candidateState({ cvPresent: false, draft: { step: 1, fields: {}, messages: [] } }),
    ready: (p) => expect(p.getByRole('heading', { name: 'Do you have a CV?' })).toBeVisible(),
  },
  {
    name: 'onboarding simple path',
    next: '/onboarding/',
    state: () => candidateState({ cvPresent: false, draft: { step: 1, fields: {}, messages: [] } }),
    ready: async (p) => {
      await p.getByRole('button', { name: /No, I don’t have a CV/ }).click();
      await expect(p.getByRole('heading', { name: 'What work do you do?' })).toBeVisible();
    },
  },
  {
    name: 'paywall',
    next: '/onboarding/?plan=starter',
    state: () => candidateState(),
    ready: (p) => expect(p.getByTestId('plan-comparison')).toBeVisible(),
  },
];

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`${scheme} mode`, () => {
    test.use({ colorScheme: scheme });
    for (const s of SCREENS) {
      test(`${s.name}: no serious or critical violations`, async ({ page }) => {
        await page.clock.setFixedTime(new Date(NOW));
        await signIn(page, s.state(), s.next);
        await s.ready(page);
        // A click may leave a control under the translucent sticky header;
        // measure the page as people land on it.
        await page.evaluate(() => window.scrollTo(0, 0));
        const results = await new AxeBuilder({ page })
          .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
          .analyze();
        const blocking = results.violations
          .filter((v) => v.impact === 'serious' || v.impact === 'critical')
          .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')} ${n.failureSummary?.split('\n')[1] ?? ''}`));
        expect(blocking).toEqual([]);
      });
    }
  });
}
