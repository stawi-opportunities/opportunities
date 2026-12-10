import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import { API, ISSUER, islandReady, mockBackends } from '../support/mock';
import { candidateState, signIn } from '../support/session';
import { postingBackend } from '../support/posts';
// @ts-ignore -- plain ESM fixture module
import { JOBS, NOW, POST_SLUG } from '../fixtures/data.mjs';

// Owner decision 2026-12-10: "Apply on <site>" takes everyone, signed in or
// not, straight to the employer's or board's listing in a new tab. Signed-in
// clicks are still recorded; signed-out visitors see a soft prompt to create
// an account instead of a sign-in wall. On-site apply (posts, Hire jobs)
// still needs an account.

const JOB = JOBS[0];
const EMPLOYER = new URL(JOB.apply_url);

/** The employer's page, answered locally so the popup never leaves the test. */
async function stubEmployer(context: BrowserContext) {
  await context.route(
    (u) => u.origin === EMPLOYER.origin,
    (r) =>
      r.fulfill({
        status: 200,
        contentType: 'text/html',
        body: '<!doctype html><title>Employer listing (stub)</title><h1>Employer listing (stub)</h1>',
      })
  );
}

/** The apply beacon (POST {apiURL}/opportunities/{slug}/apply) the page sends. */
function isApplyPing(req: { url(): string; method(): string }) {
  const url = new URL(req.url());
  return req.method() === 'POST' && url.origin === API && url.pathname.endsWith(`/opportunities/${JOB.slug}/apply`);
}

/** Click the visible apply link; returns the popup it opened. */
async function followApply(page: Page) {
  const apply = page.getByTestId('apply-button').filter({ visible: true });
  const [popup] = await Promise.all([page.waitForEvent('popup'), apply.click()]);
  await popup.waitForLoadState('domcontentloaded');
  return popup;
}

test.describe('apply on the employer site (link-out listings)', () => {
  test.beforeEach(async ({ page, context }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await stubEmployer(context);
  });

  test('signed out: a real link to the employer, opened in a new tab, no sign-in; the save prompt shows', async ({
    page,
  }) => {
    await mockBackends(page);
    const authRequests: string[] = [];
    page.on('request', (r) => {
      if (new URL(r.url()).origin === ISSUER && new URL(r.url()).pathname === '/oauth2/auth') authRequests.push(r.url());
    });
    await page.goto(`/jobs/${JOB.slug}/`);
    await islandReady(page, 'mount-job-detail');

    const apply = page.getByTestId('apply-button').filter({ visible: true });
    await expect(apply).toHaveCount(1);
    await expect(apply).toHaveJSProperty('tagName', 'A');
    await expect(apply).toHaveAttribute('href', JOB.apply_url);
    await expect(apply).toHaveAttribute('target', '_blank');
    await expect(apply).toHaveAttribute('rel', /\bnoopener\b/);

    const prompt = page.getByTestId('apply-save-prompt').filter({ visible: true });
    await expect(prompt).toHaveCount(1);
    await expect(prompt).toHaveText('Save your applications: create a free account');
    await expect(prompt.getByRole('link', { name: 'create a free account' })).toHaveAttribute(
      'href',
      `/login/?next=${encodeURIComponent(`/jobs/${JOB.slug}/`)}`
    );

    const popup = await followApply(page);
    expect(popup.url()).toBe(JOB.apply_url);
    await expect(popup.getByRole('heading', { name: 'Employer listing (stub)' })).toBeVisible();
    // The job page stays where it was: no login redirect, no apply intent.
    expect(new URL(page.url()).pathname).toBe(`/jobs/${JOB.slug}/`);
    expect(new URL(page.url()).search).toBe('');
    expect(authRequests).toEqual([]);
  });

  test('signed in: the same link, the click is recorded, no save prompt', async ({ page }) => {
    await signIn(page, candidateState(), `/jobs/${JOB.slug}/`);
    await islandReady(page, 'mount-job-detail');

    const apply = page.getByTestId('apply-button').filter({ visible: true });
    await expect(apply).toHaveAttribute('href', JOB.apply_url);
    await expect(apply).toHaveAttribute('target', '_blank');
    await expect(page.getByTestId('apply-save-prompt')).toHaveCount(0);

    const ping = page.waitForRequest(isApplyPing);
    const popup = await followApply(page);
    await ping;
    expect(popup.url()).toBe(JOB.apply_url);
    expect(new URL(page.url()).pathname).toBe(`/jobs/${JOB.slug}/`);
  });

  test('an old sign-in-to-apply link (?apply=1) still opens the employer once, signed in', async ({ page }) => {
    await signIn(page, candidateState(), `/jobs/${JOB.slug}/`);
    const ping = page.waitForRequest(isApplyPing);
    const [popup] = await Promise.all([page.waitForEvent('popup'), page.goto(`/jobs/${JOB.slug}/?apply=1`)]);
    await ping;
    await popup.waitForLoadState('domcontentloaded');
    expect(popup.url()).toBe(JOB.apply_url);
    await expect.poll(() => new URL(page.url()).search).toBe('');
  });
});

test.describe('apply on Stawi CV (free posts)', () => {
  test('still needs an account: no link-out, no save prompt, the panel asks to sign in', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    await postingBackend().install(page);
    await page.goto(`/jobs/${POST_SLUG}/`);
    await islandReady(page, 'mount-job-detail');
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    await expect(page.getByTestId('apply-save-prompt')).toHaveCount(0);
    const signin = page.getByTestId('apply-panel').getByTestId('apply-signin');
    await expect(signin).toHaveText('Sign in to apply');
    await expect(signin).toHaveAttribute('href', /^\/login\/\?next=/);
  });
});
