import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, signIn, WORK_PHOTO, type PortfolioState } from '../support/session';

// "My work" (seeker portfolio, design 2026-12-03): photos of things the
// person made or did, past work and links, on a cheap phone at 360 px.
// GET /me/portfolio answering 404 (backend not deployed) hides the tab.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });
test.use({ viewport: { width: 360, height: 740 } });

const portfolio = (over: Partial<PortfolioState> = {}): PortfolioState => ({
  photos: [{ id: 'ph-a', caption: 'Braids for a wedding', width: 320, height: 240 }],
  work: [],
  links: [],
  ...over,
});

async function openWork(page: Page) {
  await page.getByRole('button', { name: 'My work', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Show your work' })).toBeVisible();
  await expect(page.getByTestId('portfolio-tab')).toBeVisible();
}

/** Every image in the tab is loaded, out of analytics and has words. */
async function expectPhotosPrivateAndLoaded(page: Page, count: number) {
  const imgs = page.getByTestId('portfolio-photos').locator('img');
  await expect(imgs).toHaveCount(count);
  for (const img of await imgs.all()) {
    await expect(img).toHaveClass(/\bph-no-capture\b/);
    await expect(img.locator('xpath=..')).toHaveClass(/\bph-no-capture\b/);
    await expect(img).toHaveAttribute('alt', /\S/);
    await expect(img).toHaveAttribute('loading', 'lazy');
    await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth)).toBeGreaterThan(0);
  }
}

async function expectNoHorizontalScroll(page: Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
}

test('add a photo, caption it, add past work and a link, save, then remove a photo', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', portfolio: portfolio() });
  await signIn(page, state, '/dashboard/#cv');
  await openWork(page);
  await expect(page.getByTestId('portfolio-privacy')).toContainText('Only you and employers you apply to');
  await expectPhotosPrivateAndLoaded(page, 1);
  await expect(page.getByAltText('Braids for a wedding')).toBeVisible();

  // Add a photo: camera or gallery, JPEG/PNG/WebP only.
  const input = page.getByTestId('portfolio-photo-input');
  await expect(input).toHaveAttribute('accept', 'image/jpeg,image/png,image/webp');
  await input.setInputFiles({ name: 'wall.jpg', mimeType: 'image/jpeg', buffer: WORK_PHOTO });
  await expect(page.getByTestId('portfolio-photo')).toHaveCount(2);
  await expectPhotosPrivateAndLoaded(page, 2);
  expect(state.posts['/me/portfolio/photos']).toHaveLength(1);
  await expect(page.getByAltText('Your work photo 2')).toBeVisible();

  // Caption it.
  await page.getByTestId('portfolio-caption').nth(1).fill('A wall I built in Nakuru');

  // Past work.
  await page.getByRole('button', { name: 'Add past work' }).click();
  await page.getByLabel('What did you do?').fill('Mason');
  await page.getByLabel('Where', { exact: true }).fill('Nakuru');
  await page.getByLabel('When', { exact: true }).fill('2019 to 2022');
  await page.getByLabel('More about it (optional)').fill('Built walls and floors for houses.');

  // A javascript: link is refused in place and nothing is sent.
  await page.getByRole('button', { name: 'Add a link' }).click();
  const link = page.getByLabel('Link', { exact: true });
  await link.fill('javascript:alert(document.cookie)');
  await link.blur();
  await expect(page.getByText('Use a web link that starts with http:// or https://.')).toBeVisible();
  await expect(link).toHaveAttribute('aria-invalid', 'true');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText('Fix the marked boxes, then save again.')).toBeVisible();
  expect(state.posts['/me/portfolio']).toBeUndefined();

  // A link copied without https:// is read as https.
  await link.fill('instagram.com/mason_kamau');
  await page.getByLabel('Name for the link (optional)').fill('My Instagram');
  await expectNoHorizontalScroll(page);
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText('Your work is saved.')).toBeVisible();
  expect(state.posts['/me/portfolio']).toEqual([
    {
      photos: [
        { id: 'ph-a', caption: 'Braids for a wedding' },
        { id: state.portfolio!.photos[1]!.id, caption: 'A wall I built in Nakuru' },
      ],
      work: [{ title: 'Mason', where: 'Nakuru', when: '2019 to 2022', description: 'Built walls and floors for houses.' }],
      links: [{ url: 'https://instagram.com/mason_kamau', label: 'My Instagram' }],
    },
  ]);
  const a = page.getByRole('link', { name: 'My Instagram' });
  await expect(a).toHaveAttribute('href', 'https://instagram.com/mason_kamau');
  await expect(a).toHaveAttribute('rel', 'nofollow noopener noreferrer');
  await expect(a).toHaveAttribute('target', '_blank');

  // Tap a photo to see it large (the full-size URL), then close.
  await page.getByRole('button', { name: 'Open photo 2' }).click();
  const viewer = page.getByRole('dialog', { name: 'Your photo' });
  const big = viewer.getByRole('img', { name: 'A wall I built in Nakuru' });
  await expect(big).toHaveAttribute('src', /\/full\?/);
  await expect(big).toHaveClass(/\bph-no-capture\b/);
  await viewer.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(viewer).toBeHidden();

  // Remove asks first; Cancel keeps it.
  await page.getByRole('button', { name: 'Remove photo 1' }).click();
  const confirm = page.getByRole('dialog', { name: 'Remove this photo?' });
  await confirm.getByRole('button', { name: 'Cancel' }).click();
  await expect(confirm).toBeHidden();
  await expect(page.getByTestId('portfolio-photo')).toHaveCount(2);
  await page.getByRole('button', { name: 'Remove photo 1' }).click();
  await confirm.getByRole('button', { name: 'Yes, remove it' }).click();
  await expect(page.getByTestId('portfolio-photo')).toHaveCount(1);
  expect(state.posts['/me/portfolio/photos/ph-a']).toHaveLength(1);
  expect(state.portfolio!.photos.map((p) => p.id)).not.toContain('ph-a');
  await expectNoHorizontalScroll(page);

  // Tap targets on the tab are at least 44 px.
  await expect(page.getByTestId('portfolio-tab').locator('button')).not.toHaveCount(0);
  // (The file input is visually hidden inside its 136 px "Add a photo" tile.)
  for (const b of await page.getByTestId('portfolio-tab').locator('button, label:has(input[type=file])').all()) {
    const box = await b.boundingBox();
    expect(box!.height).toBeGreaterThanOrEqual(44);
    expect(box!.width).toBeGreaterThanOrEqual(44);
  }
});

test('the tab stays hidden while GET /me/portfolio is not deployed (404)', async ({ page }) => {
  const answered = page.waitForResponse((r) => r.url().endsWith('/matching/me/portfolio') && r.request().method() === 'GET');
  await signIn(page, candidateState({ subscription: 'active', plan: 'starter' }), '/dashboard/#cv');
  expect((await answered).status()).toBe(404);
  await expect(page.getByRole('button', { name: 'Details', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Preferences', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'My work', exact: true })).toHaveCount(0);
  await expectNoHorizontalScroll(page);
});

test('a photo that is not a JPEG, PNG or WebP, or that the server refuses, reads plainly', async ({ page }) => {
  const state = candidateState({
    subscription: 'active',
    plan: 'starter',
    portfolio: portfolio({ photos: [], uploadError: { status: 422, body: { title: 'invalid_image', code: 'invalid_image', status: 422 } } }),
  });
  await signIn(page, state, '/dashboard/#cv');
  await openWork(page);
  const input = page.getByTestId('portfolio-photo-input');

  await input.setInputFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('hello') });
  await expect(page.getByTestId('portfolio-upload-error')).toHaveText(
    'That file is not a photo we can use. Pick a JPG, PNG or WebP photo.'
  );
  expect(state.posts['/me/portfolio/photos']).toBeUndefined();

  await input.setInputFiles({ name: 'broken.jpg', mimeType: 'image/jpeg', buffer: WORK_PHOTO });
  await expect(page.getByTestId('portfolio-upload-error')).toHaveText(
    'We could not open that photo. Try another one, or take a new photo.'
  );
  await expect(page.getByTestId('portfolio-tab').getByText(/API \d{3}/)).toHaveCount(0);
  await expect(page.getByTestId('portfolio-photo')).toHaveCount(0);
});

test('an expired photo link is read again and the photo shows', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', portfolio: portfolio({ expiredFetches: 1 }) });
  await signIn(page, state, '/dashboard/#cv');
  await openWork(page);
  await expectPhotosPrivateAndLoaded(page, 1);
  await expect(page.getByText('This photo did not load.')).toHaveCount(0);
  // The first fetch was refused (expired) and the photo came from fresh URLs.
  expect(state.portfolio!.expiredFetches).toBe(0);
});
