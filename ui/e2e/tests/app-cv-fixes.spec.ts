import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';

// CV fixes on the CV tab (GET /me/cv/fixes, API mocked): a paid seeker sees
// every fix with the reason and wording; a free seeker sees the first fix in
// full and an honest count of the rest; a seeker without a CV sees nothing.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

// SEEKER_SHOTS=1 refreshes the PR screenshots in docs/; other runs leave them alone.
const SHOTS = process.env.SEEKER_SHOTS ? '../../docs/screenshots/seeker-journey/cv-fixes' : '';

const cvFixes = {
  cv_version: 2,
  fixes: [
    {
      id: 'add-summary',
      title: 'Add a 2-line summary at the top',
      impact: 'high',
      category: 'ats',
      why: 'It is the first thing an employer reads. Say what work you do and for how long.',
      rewrite: 'Cook with six years in busy hotel kitchens, from breakfast service to banquets.',
    },
    {
      id: 'add-keywords',
      title: 'Add the words employers search for',
      impact: 'medium',
      category: 'keywords',
      why: 'Job sites match CVs on these words. Add the ones that are true for you.',
      suggestions: ['food safety', 'menu planning', 'stock control'],
    },
    {
      id: 'strengthen-bullets',
      title: 'Say what you achieved, with numbers',
      impact: 'high',
      category: 'impact',
      why: '"Cooked for 200 guests a day" says more than "cooked meals".',
    },
  ],
};

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`${scheme}`, () => {
    test.use({ colorScheme: scheme });

    test('a paid seeker sees every fix with the reason, words and wording', async ({ page }, info) => {
      const state = candidateState({ subscription: 'active', plan: 'starter', cvFixes });
      await signIn(page, state, '/dashboard/#cv');
      const panel = page.getByTestId('cv-fixes');
      await expect(panel.getByRole('heading', { name: 'Make your CV stronger' })).toBeVisible();
      await expect(panel.getByRole('listitem', { name: /^Fix \d/ })).toHaveCount(3);
      await expect(panel.getByText('Cook with six years in busy hotel kitchens', { exact: false })).toBeVisible();
      await expect(panel.getByText('stock control')).toBeVisible();
      await expect(panel.getByTestId('cv-fixes-locked')).toHaveCount(0);
      await panel.scrollIntoViewIfNeeded();
      if (SHOTS) await panel.screenshot({ path: `${SHOTS}/paid-${info.project.name}-${scheme}.png` });
    });

    test('a free seeker sees the first fix in full and the count of the rest', async ({ page }, info) => {
      const state = candidateState({ subscription: 'none', cvFixes });
      await signIn(page, state, '/dashboard/#cv');
      const panel = page.getByTestId('cv-fixes');
      await expect(panel.getByRole('listitem', { name: /^Fix \d/ })).toHaveCount(1);
      await expect(panel.getByText('It is the first thing an employer reads', { exact: false })).toBeVisible();
      await expect(panel.getByText('Cook with six years in busy hotel kitchens', { exact: false })).toBeVisible();
      const locked = panel.getByTestId('cv-fixes-locked');
      await expect(locked).toContainText('2 more fixes for your CV');
      await expect(locked).toContainText('Subscribe to see all 3, with the reason for each and what to change.');
      await expect(locked.getByRole('link', { name: 'See plans' })).toHaveAttribute('href', '/pricing/');
      // The locked fixes never reach the page.
      await expect(panel.getByText('stock control')).toHaveCount(0);
      await expect(panel.getByText('Say what you achieved')).toHaveCount(0);
      const box = await locked.getByRole('link', { name: 'See plans' }).boundingBox();
      expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
      await panel.scrollIntoViewIfNeeded();
      if (SHOTS) await panel.screenshot({ path: `${SHOTS}/free-${info.project.name}-${scheme}.png` });
    });
  });
}

test('fixes still being worked out appear once they are ready', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', cvFixes: { ...cvFixes, pendingReads: 1 } });
  await signIn(page, state, '/dashboard/#cv');
  await expect(page.locator('#cv-upload')).toBeVisible();
  await expect(page.getByTestId('cv-fixes')).toHaveCount(0);
  await expect(page.getByTestId('cv-fixes').getByRole('listitem', { name: /^Fix \d/ })).toHaveCount(3);
});

test('a seeker without a CV sees no CV fixes', async ({ page }) => {
  const state = candidateState({ subscription: 'none', cvPresent: false, cvFixes });
  await signIn(page, state, '/dashboard/#cv');
  await expect(page.locator('#cv-upload')).toBeVisible();
  await expect(page.getByTestId('cv-fixes')).toHaveCount(0);
  await expect(page.getByText('Make your CV stronger')).toHaveCount(0);
});

test('the panel stays hidden when the fixes endpoint is not deployed', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter' });
  await signIn(page, state, '/dashboard/#cv');
  await expect(page.locator('#cv-upload')).toBeVisible();
  await expect(page.getByTestId('cv-fixes')).toHaveCount(0);
});
