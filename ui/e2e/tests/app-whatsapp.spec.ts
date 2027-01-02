import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';
import { mockBackends } from '../support/mock';
import brand from '../../data/brand.json' with { type: 'json' };

// The WhatsApp invite: the group link sits in the footer of every page; the
// dashboard card is signed-in only and dismissible for 30 days.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

test('signed in: the card sits below the dashboard content; dismissing hides it, also after a reload', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/');
  const card = page.getByTestId('whatsapp-card');
  const join = card.getByRole('link', { name: 'Join on WhatsApp' });
  await expect(join).toHaveAttribute('href', brand.whatsappGroupUrl);
  await expect(join).toHaveAttribute('rel', 'noopener noreferrer');
  // Below the free dashboard's shortlist and subscribe prompt, not above them.
  const matchesBottom = await page.getByTestId('subscribe-prompt').boundingBox();
  expect((await card.boundingBox())!.y).toBeGreaterThan(matchesBottom!.y);

  await card.getByRole('button', { name: 'Not now' }).click();
  await expect(card).toHaveCount(0);
  await page.reload();
  await expect(page.getByTestId('free-plan-note')).toBeVisible();
  await expect(page.getByTestId('whatsapp-card')).toHaveCount(0);
});

test('signed out: the footer group link, never the invite card', async ({ page }) => {
  await mockBackends(page);
  for (const path of ['/', '/jobs/', '/pricing/']) {
    await page.goto(path);
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
    await expect(page.getByTestId('whatsapp-card')).toHaveCount(0);
    await expect(page.locator(`footer a[href="${brand.whatsappGroupUrl}"]`)).toHaveCount(1);
  }
});

test('320 px: both card buttons fit inside the card', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 740 });
  await signIn(page, candidateState(), '/dashboard/');
  const card = page.getByTestId('whatsapp-card');
  const box = (await card.boundingBox())!;
  for (const b of [card.getByRole('link', { name: 'Join on WhatsApp' }), card.getByRole('button', { name: 'Not now' })]) {
    const r = (await b.boundingBox())!;
    expect(r.x).toBeGreaterThanOrEqual(box.x);
    expect(r.x + r.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
});
