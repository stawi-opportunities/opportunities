import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';
import { candidateState, routeSession, signIn } from '../support/session';
import { PHONE, postingBackend, type MockPost, type PostingSeed } from '../support/posts';
// @ts-ignore -- plain ESM fixture module
import { BUSINESS_POST_SLUG, NOW, POST_SLUG } from '../fixtures/data.mjs';

// Free "post a job" on a 360 px phone: hidden until the backend says yes,
// then post → in review → live, close and renew; and the contact card on a
// post's page (the number only after a signed-in reveal).

test.use({ viewport: { width: 360, height: 740 } });
test.beforeEach(({}, info) => {
  test.skip(info.project.name !== 'mobile', 'phone flows: one project at 360 px');
});

const DAY = 86_400_000;

async function signedIn(page: Page, seed: PostingSeed | null, next = '/post-job/') {
  const backend = postingBackend(seed ?? {});
  await signIn(page, candidateState(), next, next, seed ? backend.install : undefined);
  return backend;
}

/**
 * Elements whose own text or href shows the poster's number but are not
 * inside a ph-no-capture element (PostHog would autocapture or record them).
 */
async function phoneOutsideNoCapture(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const out: string[] = [];
    document.body.querySelectorAll('*').forEach((el) => {
      const own = Array.from(el.childNodes)
        .filter((n) => n.nodeType === Node.TEXT_NODE)
        .map((n) => n.textContent ?? '')
        .join('');
      const href = el.getAttribute('href') ?? '';
      if (/712\s?345\s?678/.test(own + href) && !el.closest('.ph-no-capture')) out.push(el.outerHTML.slice(0, 100));
    });
    return out;
  });
}

/** The "Post a job — free" links in the header menu, footer and home. */
const entryLinks = (page: Page) => page.locator('[data-post-job-link]');

async function openMenu(page: Page) {
  await page.getByRole('button', { name: 'Menu', exact: true }).click();
  return page.locator('#mobile-nav');
}

test.describe('posting not available yet', () => {
  test('older backend (404): no entry points anywhere; /post-job/ says coming soon', async ({ page }) => {
    const backend = await signedIn(page, { missing: true }, '/post-job/');
    await expect(page.getByTestId('post-unavailable')).toContainText('Posting jobs is coming soon');
    await expect(page.getByTestId('post-form')).toHaveCount(0);
    expect(backend.calls.some((c) => c.method === 'GetPostingConfig')).toBe(true);

    // (Home sends a signed-in visitor on to the dashboard; a list page stays.)
    await page.goto('/jobs/');
    const menu = await openMenu(page);
    await expect(menu.getByRole('link', { name: 'My shortlist' })).toBeVisible();
    await expect(menu.getByRole('link', { name: /Post a job — free/ })).toBeHidden();
    for (const l of await entryLinks(page).all()) await expect(l).toBeHidden();
    await page.goto('/dashboard/');
    await expect(page.getByTestId('dashboard-post-job')).toHaveCount(0);
  });

  test('enabled=false behaves the same', async ({ page }) => {
    await signedIn(page, { enabled: false }, '/post-job/');
    await expect(page.getByTestId('post-unavailable')).toBeVisible();
    await page.goto('/jobs/');
    for (const l of await entryLinks(page).all()) await expect(l).toBeHidden();
  });

  test('no mocked ATS at all (default mocks): hidden, page neutral', async ({ page }) => {
    await signedIn(page, null, '/post-job/');
    await expect(page.getByTestId('post-unavailable')).toBeVisible();
  });

  test('signed out: no entry points; the page only offers sign-in', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/');
    for (const l of await entryLinks(page).all()) await expect(l).toBeHidden();
    await page.goto('/post-job/');
    const gate = page.getByTestId('post-signin');
    await expect(gate.getByRole('heading')).toHaveText('Post a job');
    await expect(gate).not.toContainText('free');
    await expect(page.getByTestId('post-form')).toHaveCount(0);
  });
});

test.describe('posting a job', () => {
  test('signed in with a phone: entry points show, post → in review → live; my posts, close', async ({ page }) => {
    const backend = await signedIn(page, {}, '/dashboard/');
    await expect(page.getByTestId('dashboard-post-job')).toBeVisible();
    const menu = await openMenu(page);
    await menu.getByRole('link', { name: 'Post a job — free' }).click();
    await expect(page).toHaveURL(/\/post-job\/$/);

    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Post a job for free');
    const form = page.getByTestId('post-form');
    // Big tap targets and nothing wider than the phone.
    const pick = form.getByRole('radio', { name: /House help/ });
    expect((await pick.boundingBox())!.height).toBeGreaterThanOrEqual(48);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);

    // Empty submit: plain-language errors, nothing sent.
    await form.getByRole('button', { name: 'Post the job' }).click();
    await expect(form.getByText('Tell people where the job is.')).toBeVisible();
    expect(backend.calls.filter((c) => c.method === 'CreatePost')).toHaveLength(0);

    await pick.click();
    await form.getByLabel('Town or area').fill('Kisumu');
    await form.getByLabel('From', { exact: true }).fill('8000');
    await form.getByLabel('To', { exact: true }).fill('10,000');
    await form.getByRole('radio', { name: 'Month' }).click();
    await form.getByLabel('Describe the job').fill('Cooking, cleaning and caring for two children. Monday to Saturday.');
    await form.getByRole('radio', { name: 'WhatsApp' }).click();
    await expect(form.getByLabel('Your phone number')).toHaveValue(PHONE);
    await form.getByRole('radio', { name: '30 days' }).click();
    await form.getByRole('button', { name: 'Post the job' }).click();

    const done = page.getByTestId('post-done');
    await expect(done.getByRole('heading')).toHaveText('Your job is in review');
    const create = backend.calls.find((c) => c.method === 'CreatePost')!;
    expect(create.headers['idempotency-key']).toMatch(/^post_/);
    expect(create.headers['connect-protocol-version']).toBe('1');
    expect(create.body).toMatchObject({
      duration_days: 30,
      post: {
        occupation: 'House help',
        town: 'Kisumu',
        country: 'KE',
        pay: { min: 8000, max: 10000, period: 'month' },
        contact_phone: PHONE,
        contact_method: 'whatsapp',
        start_date: '',
      },
    });

    const mine = page.getByTestId('my-posts');
    const row = mine.locator('li').first();
    await expect(row.getByTestId('post-state')).toHaveText('In review');
    await expect(row).toContainText('Ends in 30 days');

    // A moderator approves; seekers reveal the number.
    const id = backend.posts[0]!.id;
    backend.board[id] = 'live';
    backend.reveals[id] = 3;
    await page.reload();
    await expect(row.getByTestId('post-state')).toHaveText('Live');
    await expect(row.getByTestId('post-reveals')).toHaveText('3 people viewed your number');
    await expect(row.getByRole('link', { name: 'View' })).toHaveAttribute('href', `/jobs/house-help-${id}/`);

    // Close asks first.
    await row.getByRole('button', { name: 'Close' }).click();
    await expect(row).toContainText('Close this job?');
    await row.getByRole('button', { name: 'Yes, close it' }).click();
    await expect(mine.locator('li').first().getByTestId('post-state')).toHaveText('Closed');
    expect(backend.posts[0]!.status).toBe('closed');
    await expect(mine.locator('li').first().getByRole('button', { name: 'Edit' })).toHaveCount(0);
  });

  test('renew an expired post for a chosen time, and edit an open one', async ({ page }) => {
    const now = Date.now();
    const seed: MockPost[] = [
      {
        id: 'post_old',
        occupation: 'Cook',
        description: 'Cook lunch and dinner for a family of five.',
        town: 'Nakuru',
        country: 'KE',
        contact_phone: PHONE,
        contact_method: 'call',
        status: 'expired',
        expires_at: new Date(now - 3 * DAY).toISOString(),
        created_at: new Date(now - 24 * DAY).toISOString(),
        renewable: true,
      },
      {
        id: 'post_open',
        occupation: 'Security guard',
        description: 'Night watchman for a home in Karen, 6pm to 6am.',
        town: 'Nairobi',
        country: 'KE',
        contact_phone: PHONE,
        contact_method: 'both',
        status: 'open',
        expires_at: new Date(now + 10 * DAY).toISOString(),
        created_at: new Date(now - 11 * DAY).toISOString(),
      },
    ];
    const backend = await signedIn(page, { posts: seed, board: { post_open: 'live' } }, '/post-job/#mine');
    const mine = page.getByTestId('my-posts');
    const old = mine.locator('[data-post-id="post_old"]');
    await expect(old.getByTestId('post-state')).toHaveText('Expired');
    await old.getByRole('button', { name: 'Renew' }).click();
    await old.getByRole('radio', { name: '14 days' }).click();
    await old.getByRole('button', { name: 'Renew' }).click();
    await expect(mine.locator('[data-post-id="post_old"]')).toContainText('Ends in 14 days');
    expect(backend.calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({ id: 'post_old', duration_days: 14 });

    // Edit reuses the form, prefilled; the change goes through UpdateMyPost.
    await mine.locator('[data-post-id="post_open"]').getByRole('button', { name: 'Edit' }).click();
    const form = page.getByTestId('post-form');
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Change your job post');
    await expect(form.getByRole('radio', { name: /Security guard/ })).toHaveAttribute('aria-checked', 'true');
    await expect(form.getByLabel('Town or area')).toHaveValue('Nairobi');
    await form.getByLabel('Town or area').fill('Karen');
    await form.getByRole('button', { name: 'Save changes' }).click();
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Post a job for free');
    expect(backend.calls.find((c) => c.method === 'UpdateMyPost')!.body).toMatchObject({
      id: 'post_open',
      post: { town: 'Karen', occupation: 'Security guard' },
    });
  });

  test('server errors land on the field they are about', async ({ page }) => {
    await signedIn(page, {});
    const form = page.getByTestId('post-form');
    await form.getByRole('radio', { name: /^Cook/ }).click();
    await form.getByLabel('Town or area').fill('Mombasa');
    await form.getByLabel('Describe the job').fill('Cook needed urgently, reach me 0712345678 today.');
    // The client only warns; the server refuses.
    await expect(form.getByRole('status')).toContainText('Remove phone numbers');
    await form.getByRole('button', { name: 'Post the job' }).click();
    await expect(form.getByTestId('post-form-error')).toHaveText('Check the fields marked in red.');
    await expect(form.getByRole('alert').filter({ hasText: 'Remove phone numbers' })).toBeVisible();
  });

  test('signed in with email only: told to sign in with a phone, with a way to sign out', async ({ page }) => {
    await signedIn(page, { blocker: 'phone_required' });
    const box = page.getByTestId('post-phone-required');
    await expect(box.getByRole('heading')).toHaveText('Sign in with your phone number to post');
    await expect(box.getByRole('button', { name: 'Sign out' })).toBeVisible();
    await expect(page.getByTestId('post-form')).toHaveCount(0);
  });
});

test.describe('a post on the job page', () => {
  test.beforeEach(async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
  });

  test('signed out: pay, start and poster shown; contact needs sign-in; no number anywhere', async ({ page }) => {
    await mockBackends(page);
    const backend = postingBackend();
    await backend.install(page);
    const res = await page.goto(`/jobs/${POST_SLUG}/`);
    const html = await res!.text();
    // The server-rendered page never carries the number (nor JSON-LD for a household).
    expect(html).not.toContain('712345678');
    expect(html).not.toContain('"@type":"JobPosting"');
    expect(html).toContain('id="contact"');

    const facts = page.getByTestId('job-facts');
    await expect(facts).toContainText('KES 8,000–10,000/month');
    await expect(facts).toContainText('5 Dec 2026');
    const card = page.getByTestId('contact-card');
    await expect(card).toContainText('Posted by a household');
    await expect(card.getByTestId('contact-signin')).toHaveText('Sign in to see the phone number');
    await expect(card).toContainText('Never pay to get a job');
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    await expect(page.getByTestId('contact-button').filter({ visible: true })).toHaveText('Contact the employer');
    expect(backend.revealCalls).toHaveLength(0);

    // "Report this ad" opens the existing flag dialog.
    await islandReady(page, 'mount-job-detail');
    await card.getByRole('link', { name: 'report this ad' }).click();
    await expect(page.getByRole('dialog')).toBeVisible();
  });

  test('signed in: Show phone number reveals call and WhatsApp buttons', async ({ page }) => {
    const backend = postingBackend();
    const problems: string[] = [];
    page.on('pageerror', (e) => problems.push(`pageerror: ${e.message}`));
    page.on('console', (m) => {
      if (m.type() === 'error' && /hydrat|did not match|Minified React error|createPortal/i.test(m.text())) {
        problems.push(m.text());
      }
    });
    await signIn(page, candidateState(), `/jobs/${BUSINESS_POST_SLUG}/`, `/jobs/${BUSINESS_POST_SLUG}/`, backend.install);
    // The server article is kept and enhanced in place (data-enhance); the
    // live card replaces the server's signed-out one inside its slot.
    await islandReady(page, 'mount-job-detail');
    await expect(page.locator('[data-ssr="job"][data-enhance]')).toBeVisible();
    await expect(page.locator('[data-slot="contact"] [data-testid="contact-card"]')).toHaveCount(1);
    await expect(page.locator('#contact')).toHaveCount(1);
    await expect(page.getByTestId('contact-button').filter({ visible: true })).toHaveText('Contact the employer');
    const card = page.getByTestId('contact-card');
    await expect(card).toContainText('Posted by Mama Njeri Salon');
    await expect(card).not.toContainText('712');
    await card.getByTestId('contact-show').click();
    await expect(card.getByTestId('contact-revealed')).toContainText('+254 712 345 678');
    await expect(card.getByTestId('contact-call')).toHaveAttribute('href', `tel:${PHONE}`);
    await expect(card.getByTestId('contact-whatsapp')).toHaveAttribute('href', 'https://wa.me/254712345678');
    expect(backend.revealCalls).toEqual([BUSINESS_POST_SLUG]);
    expect(await phoneOutsideNoCapture(page)).toEqual([]);
    expect(problems).toEqual([]);
  });

  test('signed in over the daily limit: a friendly message, no number', async ({ page }) => {
    const backend = postingBackend({ contact: { [POST_SLUG]: 'limit' } });
    await signIn(page, candidateState(), `/jobs/${POST_SLUG}/`, `/jobs/${POST_SLUG}/`, backend.install);
    const card = page.getByTestId('contact-card');
    await card.getByTestId('contact-show').click();
    await expect(card.getByTestId('contact-limit')).toContainText('Try again tomorrow');
    await expect(card.getByTestId('contact-show')).toHaveCount(0);
    await expect(card.getByTestId('contact-revealed')).toHaveCount(0);
  });

  test('a post that stopped taking calls (404) says so', async ({ page }) => {
    const backend = postingBackend({ contact: { [POST_SLUG]: 'unavailable' } });
    await signIn(page, candidateState(), `/jobs/${POST_SLUG}/`, `/jobs/${POST_SLUG}/`, backend.install);
    const card = page.getByTestId('contact-card');
    await card.getByTestId('contact-show').click();
    await expect(card).toContainText('no longer taking calls');
  });
});

test('no serious or critical accessibility problems on the form, my posts and the contact card', async ({ page }) => {
  const backend = await signedIn(page, {
    posts: [
      {
        id: 'post_a',
        occupation: 'Nanny',
        description: 'Look after a two-year-old, weekdays 8 to 5.',
        town: 'Thika',
        country: 'KE',
        contact_phone: PHONE,
        contact_method: 'call',
        status: 'open',
        expires_at: new Date(Date.now() + 9 * DAY).toISOString(),
        created_at: new Date().toISOString(),
      },
    ],
  });
  await expect(page.getByTestId('my-posts')).toBeVisible();
  const scan = async () => {
    const r = await new AxeBuilder({ page }).analyze();
    return r.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical').map((v) => `${v.id}: ${v.help}`);
  };
  expect(await scan()).toEqual([]);
  await page.goto(`/jobs/${POST_SLUG}/`);
  await expect(page.getByTestId('contact-show')).toBeVisible();
  expect(await scan()).toEqual([]);
  expect(backend.revealCalls).toHaveLength(0);
});

test.describe('a job sent by WhatsApp (draft link)', () => {
  const TOKEN = 'dr_e2e_4f7a9c2b';

  test('signed out: the token leaves the URL at once, survives sign-in and prefills the form', async ({ page }) => {
    const backend = postingBackend({
      drafts: {
        [TOKEN]: {
          occupation: 'Mjenzi wa ukuta',
          description: 'Kujenga ukuta wa mawe kwa siku tano, Machakos.',
          town: 'Machakos',
          country: 'KE',
          pay: { min: 1000, max: 1200, currency: 'KES', period: 'day' },
          contact_phone: PHONE,
          contact_method: 'whatsapp',
        },
      },
    });
    const state = candidateState();
    await mockBackends(page);
    await routeSession(page, state);
    await backend.install(page);
    const sentReferer: string[] = [];
    page.on('request', (r) => {
      const ref = r.headers()['referer'];
      if (ref) sentReferer.push(ref);
    });

    await page.goto(`/post-job/?draft=${TOKEN}`);
    // Gone from the address bar before the island even renders.
    expect(new URL(page.url()).search).toBe('');
    const gate = page.getByTestId('post-signin');
    await expect(gate).toContainText('the phone number you sent the message from');
    await gate.getByRole('button', { name: 'Sign in' }).click();
    await page.waitForURL((u) => u.pathname === '/auth/callback/', { timeout: 20_000 });
    await page.waitForURL((u) => u.pathname === '/post-job/', { timeout: 20_000, waitUntil: 'load' });

    await expect(page.getByTestId('draft-note')).toHaveText(/Filled in from your WhatsApp message/);
    const form = page.getByTestId('post-form');
    await expect(form.getByLabel('Another job')).toHaveValue('Mjenzi wa ukuta');
    await expect(form.getByLabel('Town or area')).toHaveValue('Machakos');
    await expect(form.getByLabel('From', { exact: true })).toHaveValue('1000');
    await expect(form.getByRole('radio', { name: 'Day', exact: true })).toHaveAttribute('aria-checked', 'true');
    await expect(form.getByRole('radio', { name: 'WhatsApp' })).toHaveAttribute('aria-checked', 'true');
    await expect(form.getByLabel('Your phone number')).toHaveValue(PHONE);
    expect(backend.calls.filter((c) => c.method === 'ClaimPostDraft').map((c) => c.body)).toEqual([{ token: TOKEN }]);
    // Used once, then forgotten; never in a URL or Referer.
    expect(await page.evaluate(() => sessionStorage.getItem('stawi.postDraft'))).toBeNull();
    expect(page.url()).not.toContain(TOKEN);
    expect(sentReferer.filter((r) => r.includes(TOKEN))).toEqual([]);

    await form.getByRole('button', { name: 'Post the job' }).click();
    await expect(page.getByTestId('post-done')).toBeVisible();
    expect(backend.calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      post: { occupation: 'Mjenzi wa ukuta', contact_method: 'whatsapp', pay: { min: 1000, max: 1200, period: 'day' } },
    });
  });

  test('signed in with another phone: a plain message and an empty form', async ({ page }) => {
    const backend = await signedIn(page, { drafts: { [TOKEN]: 'denied' } });
    await page.goto(`/post-job/?draft=${TOKEN}`);
    expect(new URL(page.url()).search).toBe('');
    await expect(page.getByTestId('draft-error')).toContainText('Sign in with the phone number you sent the message from');
    await expect(page.getByTestId('draft-note')).toHaveCount(0);
    const form = page.getByTestId('post-form');
    await expect(form.getByLabel('Town or area')).toHaveValue('');
    await expect(form.getByLabel('Describe the job')).toHaveValue('');
    expect(backend.calls.filter((c) => c.method === 'ClaimPostDraft')).toHaveLength(1);
    expect(await page.evaluate(() => sessionStorage.getItem('stawi.postDraft'))).toBeNull();
  });
});

test('a live post: the done screen names the number only inside ph-no-capture', async ({ page }) => {
  const backend = await signedIn(page, { board: { post_1: 'live' } });
  const form = page.getByTestId('post-form');
  expect(await phoneOutsideNoCapture(page)).toEqual([]);
  await form.getByRole('radio', { name: /^Cook/ }).click();
  await form.getByLabel('Town or area').fill('Eldoret');
  await form.getByLabel('Describe the job').fill('Cook for a small school kitchen, weekdays.');
  await form.getByRole('button', { name: 'Post the job' }).click();
  await expect(page.getByTestId('post-done').getByRole('heading')).toHaveText('Your job is live');
  await expect(page.getByTestId('done-lead')).toContainText('+254 712 345 678');
  await expect(page.getByTestId('done-lead')).toHaveClass(/ph-no-capture/);
  expect(await phoneOutsideNoCapture(page)).toEqual([]);
  expect(backend.posts[0]!.id).toBe('post_1');
});
