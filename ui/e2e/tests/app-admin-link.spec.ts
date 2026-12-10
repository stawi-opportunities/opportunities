import { expect, test, type Page } from '@playwright/test';
import { API } from '../support/mock';
import { candidateState, signIn } from '../support/session';

// The header's profile widget links to the admin console for owners and
// admins (token roles) and shows nothing of it to a seeker. The console's own
// gate refuses anyone who is not a Stawi CV operator (admin.spec.ts).

test.describe.configure({ timeout: 60_000 });
test.use({ viewport: { width: 1280, height: 900 } });

async function profileInfo(page: Page) {
  await page.route(`${API}/profile/public/user/info`, (r) =>
    r.fulfill({
      status: 200,
      headers: { 'access-control-allow-origin': '*' },
      json: { sub: 'cand-1', name: 'Amina W', email: 'amina@example.test', contacts: [] },
    }),
  );
}

async function openProfileMenu(page: Page) {
  await page.getByRole('button', { name: 'Open profile menu' }).click();
  // The card has loaded once the name shows.
  await expect(page.getByText('Amina W', { exact: true })).toBeVisible();
}

test('an admin sees the Admin Panel link, to this site\'s /admin/', async ({ page }) => {
  await signIn(page, candidateState({ roles: ['admin'] }), '/dashboard/', '/dashboard/', profileInfo);
  await openProfileMenu(page);
  const link = page.getByRole('link', { name: 'Admin Panel' });
  await expect(link).toBeVisible();
  const origin = new URL(page.url()).origin;
  await expect(link).toHaveAttribute('href', `${origin}/admin/`);
});

test('a seeker does not see the Admin Panel link', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/', '/dashboard/', profileInfo);
  await openProfileMenu(page);
  await expect(page.getByRole('button', { name: /sign out|log out/i })).toBeVisible();
  // The widget reads the token's roles asynchronously after the card shows,
  // so absence is checked over a window (the admin test above shows the
  // link well within it), not once.
  const link = page.getByRole('link', { name: 'Admin Panel' });
  for (let i = 0; i < 5; i++) {
    await expect(link).toHaveCount(0);
    await page.waitForTimeout(200);
  }
});
