import { expect as baseExpect, test } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { candidateState, signIn, type CandidateState } from '../support/session';

// Settings → Account: "Let employers find you" (employer discovery opt-in).
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

function discoveryPanel(page: import('@playwright/test').Page) {
  return page.locator('#employer-discovery');
}

async function openAccount(page: import('@playwright/test').Page, state: CandidateState) {
  await signIn(page, state, '/dashboard/#settings');
  await page.getByRole('tab', { name: 'Account' }).click();
  const panel = discoveryPanel(page);
  await expect(panel).toBeVisible();
  return panel;
}

test('off by default; turning it on and off saves each time and says so', async ({ page }) => {
  const state = candidateState();
  const panel = await openAccount(page, state);
  const sw = panel.getByRole('switch', { name: 'Employers can find me' });
  await expect(sw).toBeEnabled();
  await expect(sw).toHaveAttribute('aria-checked', 'false');
  await expect(panel.getByText('Employers see your name and your job title.')).toBeVisible();
  await expect(panel.getByText('Employers never see your phone number or email.')).toBeVisible();

  await sw.click();
  await expect(sw).toHaveAttribute('aria-checked', 'true');
  await expect(page.getByText('Employers can now find you.')).toBeVisible();
  await expect(panel.getByText(/^On since /)).toBeVisible();
  expect(state.posts['/me/employer-discovery']?.at(-1)).toEqual({ discoverable: true });

  await page.reload();
  await page.getByRole('tab', { name: 'Account' }).click();
  const again = discoveryPanel(page);
  await expect(again.getByRole('switch', { name: 'Employers can find me' })).toHaveAttribute(
    'aria-checked',
    'true'
  );

  await again.getByRole('switch', { name: 'Employers can find me' }).click();
  await expect(page.getByText('Employers can no longer find you.')).toBeVisible();
  expect(state.posts['/me/employer-discovery']?.at(-1)).toEqual({ discoverable: false });
  await expect(again.getByText(/^On since /)).toHaveCount(0);
});

test('a failed save keeps it off and says so', async ({ page }) => {
  const panel = await openAccount(page, candidateState({ discoveryFails: true }));
  const sw = panel.getByRole('switch', { name: 'Employers can find me' });
  await expect(sw).toBeEnabled();
  await sw.click();
  await expect(page.getByText('We could not save that. Please try again.')).toBeVisible();
  await expect(sw).toHaveAttribute('aria-checked', 'false');
});

test('a seeker with no profile yet is asked to finish it first', async ({ page }) => {
  const panel = await openAccount(page, candidateState({ discoveryNoProfile: true }));
  const sw = panel.getByRole('switch', { name: 'Employers can find me' });
  await expect(sw).toBeEnabled();
  await sw.click();
  await expect(
    page.getByText('Finish your profile first, then you can turn this on.')
  ).toBeVisible();
  await expect(sw).toHaveAttribute('aria-checked', 'false');
});

test('the switch is a 44px target and the panel fits the screen', async ({ page }) => {
  const panel = await openAccount(page, candidateState());
  const box = (await panel.getByRole('switch').boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.width).toBeGreaterThanOrEqual(44);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
    page.viewportSize()!.width
  );
});

for (const scheme of ['light', 'dark'] as const) {
  test(`${scheme} mode: the account panel has no serious or critical violations`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await openAccount(
      page,
      candidateState({ discovery: { discoverable: true, since: '2026-12-01T08:00:00Z' } })
    );
    await page.evaluate(() => window.scrollTo(0, 0));
    const results = await new AxeBuilder({ page })
      .include('#settings-panel')
      .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'])
      .analyze();
    const blocking = results.violations
      .filter((v) => v.impact === 'serious' || v.impact === 'critical')
      .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')}`));
    expect(blocking).toEqual([]);
  });
}

// Review screenshots (not baselines): SEEKER_SHOTS=<dir>.
test.describe('screenshots', () => {
  test.skip(!process.env.SEEKER_SHOTS, 'set SEEKER_SHOTS=<dir> to capture');
  for (const scheme of ['light', 'dark'] as const) {
    test(`capture ${scheme}`, async ({ page }, info) => {
      await page.emulateMedia({ colorScheme: scheme });
      const panel = await openAccount(page, candidateState());
      const dir = process.env.SEEKER_SHOTS!;
      const name = `${info.project.name === 'mobile' ? 'phone-390' : 'desktop-1440'}-${scheme}`;
      await panel.scrollIntoViewIfNeeded();
      await page.screenshot({ path: `${dir}/${name}-off.png`, fullPage: true });
      await panel.getByRole('switch', { name: 'Employers can find me' }).click();
      await expect(panel.getByText(/^On since /)).toBeVisible();
      await page.screenshot({ path: `${dir}/${name}-on.png`, fullPage: true });
    });
  }
});
