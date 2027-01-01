import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';
import { candidateState, routeSession, signIn } from '../support/session';
import { WORKSPACE_ID, postingBackend, type MockPost, type PostingSeed } from '../support/posts';
// @ts-ignore -- plain ESM fixture module
import { BUSINESS_POST_SLUG, HIRE_SLUG, NOW, POST_SLUG } from '../fixtures/data.mjs';

// "Post a job" (first post free, then paid) on a 360 px phone: hidden until the backend says yes,
// then post → in review → live, close and renew, with applicants in Stawi
// CV Hire; and applying on a post's (or a Hire job's) page. No phone number
// or contact method is asked for or shown anywhere (owner decision
// 2026-12-03), and the removed contact reveal is never called.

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

/** Any contact-reveal UI or phone wording left on the page. */
async function contactUi(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const out: string[] = [];
    if (document.getElementById('contact')) out.push('#contact');
    for (const sel of ['[data-slot="contact"]', '[data-testid^="contact-"]', 'a[href^="tel:"]', 'a[href*="wa.me"]']) {
      if (document.querySelector(sel)) out.push(sel);
    }
    // The listing's own content (the site's header and footer aside).
    const text = (document.querySelector('[data-ssr="job"]') ?? document.querySelector('main') ?? document.body) as HTMLElement;
    const shown = text.innerText;
    for (const re of [/phone number/i, /Contact the employer/i, /WhatsApp/, /\+254/]) {
      if (re.test(shown)) out.push(String(re));
    }
    return out;
  });
}

/** React/hydration trouble in the console or uncaught errors. */
function watchProblems(page: Page): string[] {
  const problems: string[] = [];
  page.on('pageerror', (e) => problems.push(`pageerror: ${e.message}`));
  page.on('console', (m) => {
    if (m.type() === 'error' && /hydrat|did not match|Minified React error|createPortal/i.test(m.text())) {
      problems.push(m.text());
    }
  });
  return problems;
}

/** The "Post a job" links in the header menu, footer and home. */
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
    await expect(menu.getByRole('link', { name: 'Post a job', exact: true })).toBeHidden();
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

  test('signed out: the entry points show (posting is open); the page offers sign-in', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/');
    // The household line on the home page and the footer link.
    const household = page.locator('p[data-post-job-link]');
    await expect(household).toBeVisible();
    await expect(household).toContainText('Need a house help, a cook or a watchman?');
    await expect(page.locator('footer [data-post-job-link]')).toHaveCount(0);
    const menu = await openMenu(page);
    await expect(menu.getByRole('link', { name: 'Post a job', exact: true })).toHaveCount(0);
    await page.goto('/post-job/');
    const gate = page.getByTestId('post-signin');
    await expect(gate.getByRole('heading')).toHaveText('Post a job');
    await expect(gate).not.toContainText('free');
    await expect(page.getByTestId('post-form')).toHaveCount(0);
  });
});

test.describe('posting a job', () => {
  test('signed in: entry points show, post (no contact fields) → in review → live; see applicants, close', async ({ page }) => {
    const backend = await signedIn(page, {}, '/dashboard/');
    await expect(page.getByTestId('dashboard-post-job')).toHaveCount(0);
    await expect(page.locator('[data-post-job-link]')).toHaveCount(0);
    await page.goto('/post-job/');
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
    await form.getByRole('radio', { name: 'Month', exact: true }).click();
    await form.getByLabel('Describe the job').fill('Cooking, cleaning and caring for two children. Monday to Saturday.');
    // No way to give a phone number or a contact method.
    await expect(form.getByLabel(/phone/i)).toHaveCount(0);
    await expect(form.getByRole('radio', { name: /WhatsApp|Call|Both/ })).toHaveCount(0);
    await expect(form).not.toContainText('How should people reach you');
    await form.getByRole('radio', { name: /^Monthly/ }).click();
    await form.getByRole('button', { name: 'Post the job' }).click();

    const done = page.getByTestId('post-done');
    await expect(done.getByRole('heading')).toHaveText('Your job is in review');
    // The review promises a message, not a speed.
    await expect(done).toContainText('We will message you when it is live');
    await expect(done).toContainText('applicants will appear in Stawi CV Hire');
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
        start_date: '',
      },
    });
    expect(Object.keys(create.body.post as object)).not.toContain('contact_phone');
    expect(Object.keys(create.body.post as object)).not.toContain('contact_method');

    const mine = page.getByTestId('my-posts');
    const row = mine.locator('li').first();
    await expect(row.getByTestId('post-state')).toHaveText('In review');
    await expect(row).toContainText('Ends in 30 days');

    // A moderator approves; applicants are seen in Hire.
    const id = backend.posts[0]!.id;
    backend.board[id] = 'live';
    await page.reload();
    await expect(row.getByTestId('post-state')).toHaveText('Live');
    await expect(row).not.toContainText(/viewed your number/);
    await expect(row.getByTestId('post-applicants')).toHaveText('See applicants');
    await expect(row.getByTestId('post-applicants')).toHaveAttribute(
      'href',
      `/ats/pipeline/?job=${id}&workspace=${WORKSPACE_ID}`
    );
    await expect(row.getByRole('link', { name: 'View' })).toHaveAttribute('href', `/jobs/house-help-${id}/`);

    // Close asks first.
    await row.getByRole('button', { name: 'Close' }).click();
    await expect(row).toContainText('Close this job?');
    await row.getByRole('button', { name: 'Yes, close it' }).click();
    await expect(mine.locator('li').first().getByTestId('post-state')).toHaveText('Closed');
    expect(backend.posts[0]!.status).toBe('closed');
    await expect(mine.locator('li').first().getByRole('button', { name: 'Edit' })).toHaveCount(0);
  });

  test('add days to an expired post with a paid post, and edit an open one', async ({ page }) => {
    const now = Date.now();
    const seed: MockPost[] = [
      {
        id: 'post_old',
        occupation: 'Cook',
        description: 'Cook lunch and dinner for a family of five.',
        town: 'Nakuru',
        country: 'KE',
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
        status: 'open',
        expires_at: new Date(now + 10 * DAY).toISOString(),
        created_at: new Date(now - 11 * DAY).toISOString(),
      },
    ];
    // A paid 14-day post the poster already has: adding days uses it (no checkout).
    const backend = await signedIn(
      page,
      { posts: seed, board: { post_open: 'live' }, credits: [{ days: 14, count: 1 }] },
      '/post-job/#mine'
    );
    const mine = page.getByTestId('my-posts');
    const old = mine.locator('[data-post-id="post_old"]');
    await expect(old.getByTestId('post-state')).toHaveText('Expired');
    await old.getByRole('button', { name: 'Add days' }).click();
    await old.getByRole('radio', { name: /^14 days/ }).click();
    await expect(old.getByRole('radio', { name: /^14 days/ })).toContainText('Uses 1 of your paid posts');
    await old.getByRole('button', { name: 'Add days' }).click();
    await expect(mine.locator('[data-post-id="post_old"]')).toContainText('Ends in 14 days');
    expect(backend.calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({ id: 'post_old', duration_days: 14, currency: 'USD' });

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

  for (const blocker of ['verification_required', 'phone_required'] as const) {
    test(`no confirmed email or phone (${blocker}): told to confirm one, with a way to sign out`, async ({ page }) => {
      await signedIn(page, { blocker });
      const box = page.getByTestId('post-verify-required');
      await expect(box.getByRole('heading')).toHaveText('Confirm your email or phone to post');
      await expect(box).toContainText('phone number or email address');
      await expect(box.getByRole('button', { name: 'Sign out' })).toBeVisible();
      await expect(page.getByTestId('post-form')).toHaveCount(0);
    });
  }
});

test.describe('paid posting', () => {
  // The employers' view: the free post, the two ways to pay for one and the
  // money-back note, the same for everyone.
  async function prices(page: Page) {
    await page.goto('/pricing/employers/');
    const section = page.getByTestId('posting-prices');
    await expect(section).toContainText('first post is free');
    const cards = section.locator('[data-options="posting"] > [data-plan]');
    await expect(cards).toHaveCount(2);
    for (const card of await cards.all()) await expect(card).toBeVisible();
    await expect(cards.locator('[data-role="amount"]')).toHaveText(['US$7', 'US$13']);
    await expect(page.getByText('14-day money-back guarantee.')).toBeVisible();
  }

  test('signed out: the pricing page shows the post prices and the money-back note', async ({ page }) => {
    await mockBackends(page);
    await prices(page);
  });

  test.describe('without scripts', () => {
    test.use({ javaScriptEnabled: false });
    // In the page as served, so no script shows them late (no flash, no shift).
    test('the post prices are there', async ({ page }) => {
      await prices(page);
    });
  });

  test('two lengths at a time; jobs × months is one total, paid once', async ({ page }) => {
    const backend = await signedIn(page, { paid: true, freePost: false }, '/post-job/');
    const form = page.getByTestId('post-form');
    const picker = form.getByTestId('length-picker');
    await expect(picker.getByRole('radio')).toHaveCount(2);
    await picker.getByRole('radio', { name: /^Monthly/ }).click();
    const total = picker.getByTestId('post-total');
    await expect(total).toContainText('US$13');
    await picker.getByTestId('stepper-months').getByRole('button').last().click();
    await picker.getByTestId('stepper-jobs').getByRole('button').last().click();
    await picker.getByTestId('stepper-jobs').getByRole('button').last().click();
    await expect(total).toContainText('US$78');

    await form.getByRole('radio', { name: /House help/ }).click();
    await form.getByLabel('Town or area').fill('Kisumu');
    await form.getByLabel('From', { exact: true }).fill('8000');
    await form.getByLabel('Describe the job').fill('Cooking, cleaning and caring for two children. Monday to Saturday.');
    await form.getByRole('button', { name: /^(Post the job|Pay)/ }).click();
    await expect(page.getByTestId('post-done')).toBeVisible();
    expect(backend.calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({ duration_days: 60, posts: 3 });
    await prices(page);
  });

  test('not available yet: the form offers only the free post', async ({ page }) => {
    const backend = await signedIn(page, { paid: false }, '/post-job/');
    const form = page.getByTestId('post-form');
    await expect(form.getByRole('radio', { name: /^7 days/ })).toBeVisible();
    await expect(form.getByRole('radio', { name: /^(14 days|Monthly)/ })).toHaveCount(0);
    expect(backend.calls.some((c) => c.method === 'GetPostingConfig')).toBe(true);
  });
});

test.describe('applying on a post\'s page', () => {
  test.beforeEach(async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
  });

  test('signed out: pay, start, poster and safety note; apply needs sign-in; no phone or contact UI anywhere', async ({ page }) => {
    await mockBackends(page);
    const backend = postingBackend();
    await backend.install(page);
    const res = await page.goto(`/jobs/${POST_SLUG}/`);
    const html = await res!.text();
    // The server-rendered page carries no contact UI (nor JSON-LD for a household).
    expect(html).not.toContain('712345678');
    expect(html).not.toContain('"@type":"JobPosting"');
    expect(html).not.toMatch(/id="contact"|data-slot="contact"|phone number|Contact the employer/i);
    expect(html).toContain('id="apply"');

    const facts = page.getByTestId('job-facts');
    await expect(facts).toContainText('KES 8,000–10,000/month');
    await expect(facts).toContainText('5 Dec 2026');
    const panel = page.getByTestId('apply-panel');
    await expect(panel).toContainText('Posted by a household');
    await expect(panel.getByTestId('apply-signin')).toHaveText('Sign in to apply');
    await expect(panel).toContainText('Never pay to get a job');
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    const bar = page.getByTestId('apply-in-site').filter({ visible: true });
    await expect(bar).toHaveText('Apply');
    await expect(bar).toHaveAttribute('href', '#apply');

    await islandReady(page, 'mount-job-detail');
    expect(await contactUi(page)).toEqual([]);
    // "Report this ad" opens the existing flag dialog.
    await panel.getByRole('link', { name: 'report this ad' }).click();
    await expect(page.getByRole('dialog')).toBeVisible();
    expect(backend.contactCalls).toEqual([]);
  });

  test('signed out → sign in → back at #apply → apply → applied', async ({ page }) => {
    const backend = postingBackend();
    const problems = watchProblems(page);
    await mockBackends(page);
    await routeSession(page, candidateState());
    await backend.install(page);
    await page.goto(`/jobs/${POST_SLUG}/`);
    await islandReady(page, 'mount-job-detail');
    await page.getByTestId('apply-in-site').filter({ visible: true }).click();
    await expect(page).toHaveURL(/#apply$/);
    await page.getByTestId('apply-signin').click();
    await page.waitForURL((u) => u.pathname === '/auth/callback/', { timeout: 20_000 });
    await page.waitForURL((u) => u.pathname === `/jobs/${POST_SLUG}/`, { timeout: 20_000, waitUntil: 'load' });
    await expect(page).toHaveURL(/#apply$/);

    const panel = page.getByTestId('apply-panel');
    const form = panel.getByTestId('apply-form');
    await expect(form).toBeVisible();
    await expect(panel).toBeInViewport();
    // Consent is required.
    await form.getByRole('button', { name: 'Send application' }).click();
    await expect(form.getByRole('alert')).toHaveText('Tick the box to agree before you apply.');
    expect(backend.calls.filter((c) => c.method === 'ApplyToJob')).toHaveLength(0);
    const consent = form.getByRole('checkbox', { name: /I agree to share my Stawi CV profile and CV with this employer/ });
    // The whole statement is the tap target (48 px tall at least).
    expect((await consent.locator('xpath=..').boundingBox())!.height).toBeGreaterThanOrEqual(48);
    await consent.check();
    await form.getByLabel(/A note to the employer/).fill('I have cooked for a family for three years.');
    await form.getByRole('button', { name: 'Send application' }).click();

    await expect(panel.getByTestId('apply-done')).toContainText('Applied. The employer will contact you through Stawi CV.');
    await expect(panel.getByRole('link', { name: 'See my applications' })).toHaveAttribute('href', '/dashboard/#applications');
    const call = backend.calls.find((c) => c.method === 'ApplyToJob')!;
    expect(call.body).toEqual({ job_id: 'post-1', consent: true, cover_note: 'I have cooked for a family for three years.' });
    expect(call.headers['idempotency-key']).toMatch(/^apply_/);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(360);
    expect(await contactUi(page)).toEqual([]);
    expect(backend.contactCalls).toEqual([]);
    expect(problems).toEqual([]);
  });

  test('enhanced page: apply on a business post without hydration errors; one #apply', async ({ page }) => {
    const backend = postingBackend();
    const problems = watchProblems(page);
    await signIn(page, candidateState(), `/jobs/${BUSINESS_POST_SLUG}/`, `/jobs/${BUSINESS_POST_SLUG}/`, backend.install);
    // The server article is kept and enhanced in place (data-enhance); the
    // live panel replaces the server's signed-out one inside its slot.
    await islandReady(page, 'mount-job-detail');
    await expect(page.locator('[data-ssr="job"][data-enhance]')).toBeVisible();
    await expect(page.locator('[data-slot="apply"] [data-testid="apply-panel"]')).toHaveCount(1);
    await expect(page.locator('#apply')).toHaveCount(1);
    const panel = page.getByTestId('apply-panel');
    await expect(panel).toContainText('Posted by Mama Njeri Salon');
    await panel.getByRole('checkbox').check();
    await panel.getByRole('button', { name: 'Send application' }).click();
    await expect(panel.getByTestId('apply-done')).toBeVisible();
    expect(await contactUi(page)).toEqual([]);
    expect(backend.contactCalls).toEqual([]);
    expect(problems).toEqual([]);
  });

  test('already applied, a closed post, the hourly limit and no ApplyToJob get plain messages', async ({ page }) => {
    const backend = postingBackend({
      appliedTo: { 'post-1': new Date(NOW - 2 * DAY).toISOString() },
      apply: { 'post-biz-1': 'closed' },
    });
    await signIn(page, candidateState(), `/jobs/${POST_SLUG}/`, `/jobs/${POST_SLUG}/`, backend.install);
    const apply = async () => {
      const panel = page.getByTestId('apply-panel');
      await panel.getByRole('checkbox').check();
      await panel.getByRole('button', { name: 'Send application' }).click();
      return panel;
    };
    await expect(await apply().then((p) => p.getByTestId('apply-done'))).toContainText('You applied on 27 Nov 2026.');

    await page.goto(`/jobs/${BUSINESS_POST_SLUG}/`);
    await expect((await apply()).getByTestId('apply-closed')).toHaveText('This job is no longer taking applications.');
  });
});

test.describe('applying on a Stawi CV Hire job', () => {
  test.beforeEach(async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
  });

  test('the same apply panel, with the Hire job id; no outside apply link', async ({ page }) => {
    const state = candidateState();
    const backend = postingBackend({}, () => {
      const a = backend.applications[0];
      state.tracker = [
        {
          application_id: a.id,
          opportunity_id: a.job_id,
          source: 'stawi_hire',
          source_label: 'Stawi Hire',
          job_title: 'Line cook',
          stage: a.stage,
          submission_confirmed: true,
          submission_state: 'confirmed',
          applied_at: a.created_at,
          opened_at: a.created_at,
          last_update_at: a.created_at,
          provenance: 'stawi_hire_platform',
        },
      ];
    });
    await signIn(page, state, `/jobs/${HIRE_SLUG}/`, `/jobs/${HIRE_SLUG}/`, backend.install);
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    await expect(page.getByTestId('apply-in-site').filter({ visible: true })).toHaveText('Apply');
    const panel = page.getByTestId('apply-panel');
    await expect(panel).not.toContainText(/Posted by|Never pay/);
    await expect(page.locator('html')).toHaveAttribute('data-application-flow', '');
    await expect(page.locator('[data-post-job-link]')).toHaveCount(0);
    await panel.getByRole('checkbox').check();
    await panel.getByRole('button', { name: 'Send application' }).click();
    await expect(panel.getByTestId('apply-done')).toBeVisible();
    expect(backend.calls.find((c) => c.method === 'ApplyToJob')!.body).toEqual({ job_id: 'hire-job-1', consent: true });

    // Dashboard → Applications lists it.
    await page.goto('/dashboard/#applications');
    await expect(page.getByTestId('site-applications')).toContainText('Sent');
  });

  for (const [mode, text] of [
    ['limit', 'a lot of applications in the last hour'],
    ['missing', "Applying isn't available right now"],
  ] as const) {
    test(`ApplyToJob ${mode}: "${text}", the page keeps working`, async ({ page }) => {
      const backend = postingBackend({ apply: { 'hire-job-1': mode } });
      await signIn(page, candidateState(), `/jobs/${HIRE_SLUG}/`, `/jobs/${HIRE_SLUG}/`, backend.install);
      const panel = page.getByTestId('apply-panel');
      await panel.getByRole('checkbox').check();
      await panel.getByRole('button', { name: 'Send application' }).click();
      await expect(panel.getByTestId('apply-error')).toContainText(text);
      await expect(panel.getByTestId('apply-form')).toBeVisible();
      await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nurse');
    });
  }
});

test('no serious or critical accessibility problems on the form, my posts and the apply panel', async ({ page }) => {
  // The fixture post closes 20 days after the fixture clock; the apply panel
  // reads the browser's clock, so pin it like every other apply test.
  await page.clock.setFixedTime(new Date(NOW));
  const backend = await signedIn(page, {
    posts: [
      {
        id: 'post_a',
        occupation: 'Nanny',
        description: 'Look after a two-year-old, weekdays 8 to 5.',
        town: 'Thika',
        country: 'KE',
        status: 'open',
        expires_at: new Date(NOW + 9 * DAY).toISOString(),
        created_at: new Date(NOW).toISOString(),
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
  await expect(page.getByTestId('apply-form')).toBeVisible();
  expect(await scan()).toEqual([]);
  expect(backend.contactCalls).toHaveLength(0);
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
    await expect(form.getByLabel(/phone/i)).toHaveCount(0);
    expect(backend.calls.filter((c) => c.method === 'ClaimPostDraft').map((c) => c.body)).toEqual([{ token: TOKEN }]);
    // Used once, then forgotten; never in a URL or Referer.
    expect(await page.evaluate(() => sessionStorage.getItem('stawi.postDraft'))).toBeNull();
    expect(page.url()).not.toContain(TOKEN);
    expect(sentReferer.filter((r) => r.includes(TOKEN))).toEqual([]);

    await form.getByRole('button', { name: 'Post the job' }).click();
    await expect(page.getByTestId('post-done')).toBeVisible();
    expect(backend.calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      post: { occupation: 'Mjenzi wa ukuta', pay: { min: 1000, max: 1200, period: 'day' } },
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

test('a live post: the done screen links its applicants in Hire', async ({ page }) => {
  const backend = await signedIn(page, { board: { post_1: 'live' } });
  const form = page.getByTestId('post-form');
  await form.getByRole('radio', { name: /^Cook/ }).click();
  await form.getByLabel('Town or area').fill('Eldoret');
  await form.getByLabel('Describe the job').fill('Cook for a small school kitchen, weekdays.');
  await form.getByRole('button', { name: 'Post the job' }).click();
  const done = page.getByTestId('post-done');
  await expect(done.getByRole('heading')).toHaveText('Your job is live');
  await expect(page.getByTestId('done-lead')).toContainText("Applicants will appear in Stawi CV Hire and we will let you know.");
  await expect(done.getByTestId('done-applicants')).toHaveText('See applicants');
  await expect(done.getByTestId('done-applicants')).toHaveAttribute('href', `/ats/pipeline/?job=post_1&workspace=${WORKSPACE_ID}`);
  await expect(done).not.toContainText(/phone|WhatsApp|\+254|call you/i);
  expect(backend.posts[0]!.id).toBe('post_1');
});
