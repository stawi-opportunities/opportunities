import { expect, test } from '@playwright/test';
import { ISSUER, mockBackends } from '../support/mock';
import { daysUntil } from '../../app/src/utils/deadline';
// @ts-ignore -- plain ESM fixture module
import { EXPIRED_SLUG, JOBS, MISSING_SLUG, NOW, SCHOLARSHIP_SLUG, XSS_SLUG } from '../fixtures/data.mjs';

const JOB = JOBS[0];

test.describe('search → job → apply', () => {
  test('find a job, read it, and the apply button names the destination', async ({ page, viewport }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    await page.goto('/search/?q=enterprise');
    await page.getByRole('link', { name: 'Enterprise Project Manager' }).click();
    await expect(page).toHaveURL(new RegExp(`/jobs/${JOB.slug}/$`));

    await expect(page.getByRole('heading', { level: 1 })).toHaveText('Enterprise Project Manager');
    const facts = page.getByTestId('job-facts');
    await expect(facts).toContainText('Nairobi, Kenya');
    await expect(facts).toContainText('Full-time');
    await expect(facts).toContainText('Not stated');
    // The article (with its timeline) is the server's render, on the server's
    // clock: the page clock above does not reach the Pages Function.
    const left = daysUntil(JOB.deadline, Date.now());
    await expect(page.getByRole('group', { name: new RegExp(`${left} days left, closes 27 Dec`) })).toBeVisible();
    // Section labels in the description became headings.
    await expect(page.getByRole('heading', { name: 'The role entails' })).toBeVisible();

    const apply = page.getByTestId('apply-button').filter({ visible: true });
    await expect(apply).toHaveCount(1);
    await expect(apply).toHaveText('Apply on brightermonday.co.ke');
    // Phones get the sticky bar; desktops the apply card.
    const box = await apply.boundingBox();
    if ((viewport?.width ?? 0) < 1024) expect(box!.y + box!.height).toBeGreaterThan(viewport!.height - 90);

    // Signed out: applying goes through sign-in and remembers the intent.
    await apply.click();
    await page.waitForURL((u) => u.origin === ISSUER && u.pathname === '/oauth2/auth');
  });

  test('a javascript: apply link is never offered, before or after hydration', async ({ page }) => {
    const errors: string[] = [];
    page.on('dialog', (d) => {
      errors.push(d.message());
      void d.dismiss();
    });
    await mockBackends(page);
    await page.goto(`/jobs/${XSS_SLUG}/`);
    await expect(page.getByRole('heading', { level: 1 })).toContainText('Evil');
    await page.waitForLoadState('networkidle');
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    expect(errors).toEqual([]);
  });

  test('similar jobs link to other listings, including other kinds', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    const similar = page.getByRole('region', { name: 'Similar jobs' });
    await expect(similar.getByRole('link', { name: 'DAAD Masters Scholarship 2027' })).toHaveAttribute(
      'href',
      `/scholarships/${SCHOLARSHIP_SLUG}/`
    );
  });

  test('"More from" the employer sits above similar jobs; a job is never in both', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    // The heading uses the API's employer name, entity-decoded (fixture: 'Canonical &amp; Co').
    const more = page.getByRole('region', { name: 'More from Canonical & Co' });
    await expect(more.getByRole('link')).toHaveCount(1);
    const similar = page.getByRole('region', { name: 'Similar jobs' });
    await expect(similar.getByRole('link')).toHaveCount(3);
    const sameTitle = await more.getByRole('link').first().textContent();
    await expect(similar.getByRole('link', { name: sameTitle ?? '' })).toHaveCount(0);
  });

  test('an API without the split lists: only "Similar jobs", no empty employer section', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOBS[1].slug}/`);
    await expect(page.getByRole('region', { name: 'Similar jobs' }).getByRole('link').first()).toBeVisible();
    await expect(page.getByRole('region', { name: /^More from/ })).toHaveCount(0);
  });

  test('"Ask about this job" opens a labelled sheet that Escape closes', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    await page.getByRole('button', { name: 'Ask about this job' }).filter({ visible: true }).click();
    const sheet = page.getByRole('dialog', { name: 'Ask about this job' });
    await expect(sheet).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(sheet).toBeHidden();
  });

  test('a closed listing says so and offers open ones instead of Apply', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    await page.goto(`/jobs/${EXPIRED_SLUG}/`);
    await expect(page.getByRole('status').filter({ hasText: /closed|expired|no longer/i })).toBeVisible();
    await expect(page.getByTestId('apply-button')).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Browse open jobs' }).first()).toHaveAttribute('href', '/jobs/');
  });

  test('a missing listing answers 404 with the site not-found page and a way on', async ({ page }) => {
    await mockBackends(page);
    const res = await page.goto(`/jobs/${MISSING_SLUG}/`);
    expect(res?.status()).toBe(404);
    await expect(page.getByRole('heading', { level: 1 })).toHaveText('This page has moved on.');
    await expect(page.getByRole('search', { name: 'Search jobs' })).toBeVisible();
  });

  test('the page does not shift while it loads', async ({ page }) => {
    await mockBackends(page);
    await page.addInitScript(() => {
      (window as unknown as { __cls: number }).__cls = 0;
      new PerformanceObserver((list) => {
        for (const e of list.getEntries() as unknown as { value: number; hadRecentInput: boolean }[]) {
          if (!e.hadRecentInput) (window as unknown as { __cls: number }).__cls += e.value;
        }
      }).observe({ type: 'layout-shift', buffered: true });
    });
    await page.goto(`/jobs/${JOB.slug}/`);
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
    await page.waitForLoadState('networkidle');
    const cls = await page.evaluate(() => (window as unknown as { __cls: number }).__cls);
    expect(cls).toBeLessThan(0.1);
  });
});
