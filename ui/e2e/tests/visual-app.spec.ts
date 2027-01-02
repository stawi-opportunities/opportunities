import { expect as baseExpect, test, type Page } from '@playwright/test';
import { visitFrom } from '../support/mock';
import { candidateState, signIn, type CandidateState } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// Signed-in screens wait on the auth runtime and several API calls; give
// them headroom on loaded dev machines (CI runs two workers).
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

// Visual regression for the signed-in candidate app at 390 and 1440, light
// and dark. Same rules as tests/visual.spec.ts: runs only in the pinned
// Playwright image (ui/e2e/visual.sh tests/visual-app.spec.ts).
const SCREENS: { name: string; next: string; state: () => CandidateState; ready: (p: Page) => Promise<void> }[] = [
  {
    name: 'dashboard-free',
    next: '/dashboard/',
    state: () => candidateState(),
    ready: (p) => expect(p.getByTestId('free-plan-note')).toBeVisible(),
  },
  {
    name: 'dashboard-paid',
    next: '/dashboard/',
    state: () => candidateState({ subscription: 'active', plan: 'starter' }),
    ready: (p) => expect(p.getByText(/^Match 12:/)).toBeVisible(),
  },
  {
    name: 'onboarding-step1',
    next: '/onboarding/',
    state: () => candidateState({ cvPresent: false, draft: { step: 1, fields: {}, messages: [] } }),
    ready: (p) => expect(p.getByRole('heading', { name: 'Do you have a CV?' })).toBeVisible(),
  },
  {
    name: 'onboarding-simple-job',
    next: '/onboarding/',
    state: () => candidateState({ cvPresent: false, draft: { step: 1, fields: {}, messages: [] } }),
    ready: async (p) => {
      await p.getByRole('button', { name: /No, I don’t have a CV/ }).click();
      await expect(p.getByRole('heading', { name: 'What work do you do?' })).toBeVisible();
    },
  },
  {
    name: 'onboarding-phone-unknown-country',
    next: '/onboarding/',
    state: () => candidateState({ cvPresent: false, draft: { step: 1, fields: {}, messages: [] } }),
    ready: async (p) => {
      await p.getByRole('button', { name: /No, I don’t have a CV/ }).click();
      await p.getByRole('button', { name: /^Cook/ }).click();
      await p.getByTestId('simple-next').click();
      await p.getByRole('button', { name: /3 to 5 years/ }).click();
      await p.getByLabel('Search countries').fill('uk');
      await p.getByRole('button', { name: 'United Kingdom' }).click();
      await p.getByTestId('simple-next').click();
      await p.getByTestId('simple-skip').click();
      await p.getByTestId('simple-skip').click();
      await p.getByLabel('Phone number').fill('07400 123456');
      await p.getByTestId('simple-finish').click();
      await expect(p.getByTestId('simple-error')).toContainText('Choose the country this number is from');
    },
  },
  {
    name: 'paywall',
    next: '/onboarding/?plan=starter',
    state: () => candidateState(),
    ready: (p) => expect(p.getByTestId('plan-comparison')).toBeVisible(),
  },
];

test.skip(!process.env.VISUAL, 'visual regression runs in the pinned image: ui/e2e/visual.sh');

for (const scheme of ['light', 'dark'] as const) {
  test.describe(scheme, () => {
    test.use({ colorScheme: scheme });
    for (const s of SCREENS) {
      test(s.name, async ({ page }) => {
        await page.clock.setFixedTime(new Date(NOW));
        // Not wherever this machine is. XX is Cloudflare's "unknown".
        const cc = s.name.endsWith('unknown-country') ? 'XX' : 'KE';
        await signIn(page, s.state(), s.next, s.next, (p) => visitFrom(p, cc));
        await s.ready(page);
        await page.waitForLoadState('networkidle');
        await page.evaluate(() => document.fonts.ready);
        // The account avatar is drawn by a third-party widget; mask it.
        // Nothing may push the page wider than the phone (a full-page shot would hide it).
        const vw = page.viewportSize()?.width ?? 0;
        expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(vw);
        await expect(page).toHaveScreenshot(`${s.name}--${scheme}.png`, {
          fullPage: true,
          mask: [page.locator('#mount-account')],
        });
      });
    }
  });
}
