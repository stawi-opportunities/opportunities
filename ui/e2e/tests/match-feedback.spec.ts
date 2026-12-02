import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { JOBS, NOW } from '../fixtures/data.mjs';

// "Good match" / "Not for me" on the shortlist and the listing page, at 390
// and 1440 (projects). The UI ships before the backend: with the endpoint
// missing (404) the cards stay as they were.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

test('endpoint not deployed: shortlist keeps Dismiss and shows no feedback buttons', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter' });
  await signIn(page, state);
  const list = page.getByRole('tabpanel');
  await expect(list.getByText(/^Match 12:/)).toBeVisible();
  await expect(list.getByRole('button', { name: 'Dismiss match' }).first()).toBeVisible();
  await expect(list.getByRole('button', { name: /Good match/ })).toHaveCount(0);
  await expect(list.getByRole('button', { name: /Not for me/ })).toHaveCount(0);
});

test('shortlist: not for me hides the card at once, takes a reason, and Undo brings it back', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', feedback: {} });
  await signIn(page, state);
  const list = page.getByRole('tabpanel');
  const first = list.getByRole('button', { name: /^Not for me: Match 01:/ });
  await expect(first).toBeVisible();
  // Not for me replaces Dismiss; every card is rateable.
  await expect(list.getByRole('button', { name: 'Dismiss match' })).toHaveCount(0);
  await expect(list.getByRole('button', { name: /^Good match: / })).toHaveCount(state.matches.length);
  // Tap targets are at least 44px tall on every layout.
  const box = await first.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);

  await first.click();
  const hidden = list.getByTestId('match-hidden');
  await expect(hidden).toContainText('Hidden: Match 01:');
  expect(state.posts['/me/match-feedback/opp-0']?.at(-1)).toEqual({ vote: 'not_for_me', source: 'shortlist' });
  const toast = page.getByRole('status').filter({ hasText: 'Hidden from your shortlist and emails.' });
  await expect(toast).toBeVisible();

  // One optional chip refines the vote.
  await hidden.getByRole('button', { name: 'Wrong level' }).click();
  await expect(hidden.getByRole('button', { name: 'Wrong level' })).toHaveAttribute('aria-pressed', 'true');
  expect(state.posts['/me/match-feedback/opp-0']?.at(-1)).toEqual({
    vote: 'not_for_me',
    reason: 'wrong_level',
    source: 'shortlist',
  });

  // Undo clears the vote and restores the card.
  await toast.getByRole('button', { name: 'Undo' }).click();
  await expect(list.getByTestId('match-hidden')).toHaveCount(0);
  await expect(list.getByText(/^Match 01:/)).toBeVisible();
  await expect.poll(() => state.feedback?.['opp-0']).toBeUndefined();
});

test('shortlist: a good match shows pressed and is remembered on reload', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', feedback: {} });
  await signIn(page, state);
  const good = page.getByRole('button', { name: /^Good match: Match 02:/ });
  await good.click();
  await expect(good).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('status').filter({ hasText: 'It helps us tune your matches' })).toBeVisible();
  expect(state.feedback?.['opp-1']?.vote).toBe('good');
  await page.reload();
  await expect(page.getByRole('button', { name: /^Good match: Match 02:/ })).toHaveAttribute('aria-pressed', 'true');
});

test('listing page: the fit panel asks whether it is a good match; other text is optional', async ({ page }) => {
  const job = JOBS[0] as { slug: string; title: string };
  const state = candidateState({ feedback: {} });
  await signIn(page, state, `/jobs/${job.slug}/`);
  // One copy of the panel is on screen per layout (phone: in the article;
  // desktop: in the sidebar).
  const panel = page.getByTestId('match-feedback').locator('visible=true');
  await expect(page.getByText('Is this a good match for you?').locator('visible=true')).toBeVisible();
  const notForMe = panel.getByRole('button', { name: `Not for me: ${job.title}` });
  await notForMe.scrollIntoViewIfNeeded();
  await notForMe.click();
  await expect(notForMe).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('status').filter({ hasText: 'won’t show this one' })).toBeVisible();
  await panel.getByRole('button', { name: 'Other' }).click();
  await panel.getByLabel('Tell us what was off (optional)').fill('Needs a driving licence');
  await panel.getByRole('button', { name: 'Save' }).click();
  // The vote is keyed by the listing's canonical id.
  const [id] = Object.keys(state.feedback ?? {});
  expect(id).toBeTruthy();
  await expect.poll(() => state.feedback?.[id!]).toEqual({
    vote: 'not_for_me',
    reason: 'other',
    reason_text: 'Needs a driving licence',
  });
  expect(state.posts[`/me/match-feedback/${id}`]?.[0]).toEqual({ vote: 'not_for_me', source: 'listing' });
});

test('listing page: no feedback while the endpoint is not deployed', async ({ page }) => {
  const job = JOBS[0] as { slug: string };
  await signIn(page, candidateState(), `/jobs/${job.slug}/`);
  await expect(page.getByText('How well do you fit?').locator('visible=true')).toBeVisible();
  await expect(page.getByText('Is this a good match for you?')).toHaveCount(0);
});

test('hidden card: Undo stays on the line after the toast is gone and works from the keyboard', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', feedback: {} });
  await signIn(page, state);
  const list = page.getByRole('tabpanel');
  const notForMe = list.getByRole('button', { name: /^Not for me: Match 03:/ });
  await notForMe.focus();
  await page.keyboard.press('Enter');
  const undo = list.getByRole('button', { name: /^Undo: show Match 03:/ });
  // Focus moves to the line's Undo when the card collapses.
  await expect(undo).toBeFocused();
  await page.getByTestId('toast').getByRole('button', { name: 'Dismiss notification' }).click();
  await expect(page.getByTestId('toast')).toHaveCount(0);
  await undo.focus();
  await page.keyboard.press('Enter');
  await expect(list.getByTestId('match-hidden')).toHaveCount(0);
  await expect.poll(() => state.feedback?.['opp-2']).toBeUndefined();
});

test('location nudge: shown after two wrong-location answers, and Reset clears it', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', feedback: {} });
  await signIn(page, state);
  const list = page.getByRole('tabpanel');
  await expect(page.getByTestId('location-nudge')).toHaveCount(0);
  for (const n of ['01', '02']) {
    await list.getByRole('button', { name: new RegExp(`^Not for me: Match ${n}:`) }).click();
    const hidden = list.getByTestId('match-hidden').filter({ hasText: `Match ${n}:` });
    await hidden.getByRole('button', { name: 'Wrong location' }).click();
    await expect(hidden.getByRole('button', { name: 'Wrong location' })).toHaveAttribute('aria-pressed', 'true');
  }
  const nudge = page.getByTestId('location-nudge');
  await expect(nudge).toContainText('Fewer on-site roles in Germany');
  await nudge.getByRole('button', { name: /^Reset/ }).click();
  await expect(page.getByTestId('location-nudge')).toHaveCount(0);
  await expect(page.getByText('On-site roles in Germany will show again.')).toBeVisible();
  expect(state.nudge).toEqual([]);
});
