import { expect, test } from '@playwright/test';
import { islandReady, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { ENDED_TODAY_SLUG, EXPIRED_SLUG, HIRE_SLUG, JOBS, LAST_DAY_SLUG, MISSING_SLUG, NOW, SCHOLARSHIP_SLUG, XSS_SLUG } from '../fixtures/data.mjs';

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
    await expect(page.getByRole('group', { name: /28 days left, closes 27 Dec/ })).toBeVisible();
    // Section labels in the description became headings.
    await expect(page.getByRole('heading', { name: 'The role entails' })).toBeVisible();

    const apply = page.getByTestId('apply-button').filter({ visible: true });
    await expect(apply).toHaveCount(1);
    await expect(apply).toHaveText('Apply on brightermonday.co.ke (opens in a new tab)');
    await expect(apply).toHaveAccessibleName('Apply on brightermonday.co.ke (opens in a new tab)');
    // Phones get the sticky bar; desktops the apply card.
    // The island may swap the server markup while hydrating, so the box can
    // briefly be null: poll until the bar is laid out.
    if ((viewport?.width ?? 0) < 1024) {
      await expect
        .poll(async () => {
          const box = await apply.boundingBox();
          return box ? box.y + box.height : 0;
        })
        .toBeGreaterThan(viewport!.height - 90);
    }

    // Signed out: the button is a plain link to the employer's listing
    // (apply-linkout.spec.ts follows it).
    await expect(apply).toHaveAttribute('href', JOB.apply_url);
    await expect(apply).toHaveAttribute('target', '_blank');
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

  test('similar jobs come before "More from" the employer; a job is never in both', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    // The heading uses the API's employer name, entity-decoded (fixture: 'Canonical &amp; Co').
    const more = page.getByRole('region', { name: 'More from Canonical & Co' });
    await expect(more.getByRole('link')).toHaveCount(1);
    const similar = page.getByRole('region', { name: 'Similar jobs' });
    await expect(similar.getByRole('link')).toHaveCount(3);
    const sameTitle = await more.getByRole('link').first().textContent();
    await expect(similar.getByRole('link', { name: sameTitle ?? '' })).toHaveCount(0);
    const headings = await page.getByRole('heading', { level: 2 }).allTextContents();
    expect(headings.indexOf('Similar jobs')).toBeGreaterThanOrEqual(0);
    expect(headings.indexOf('Similar jobs')).toBeLessThan(headings.indexOf('More from Canonical & Co'));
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

  // The server and the island each decide whether a listing is closed: on its
  // deadline day they must give the same answer.
  test('a date-only deadline keeps Apply through its whole day, on the server and after hydration', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    const res = await page.goto(`/jobs/${LAST_DAY_SLUG}/`);
    expect(res?.status()).toBe(200);
    expect(await res!.text()).toContain('data-testid="apply-button"');
    await islandReady(page, 'mount-job-detail');
    await expect(page.getByRole('group', { name: /Closes today/ })).toBeVisible();
    await expect(page.getByTestId('apply-button').filter({ visible: true })).toHaveAttribute('href', JOB.apply_url);
    await expect(page.getByRole('link', { name: 'Browse open jobs' })).toHaveCount(0);
  });

  test('a post that ended earlier today is closed, on the server and after hydration', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    const res = await page.goto(`/jobs/${ENDED_TODAY_SLUG}/`);
    expect(res?.status()).toBe(410);
    const html = await res!.text();
    expect(html).toContain('data-testid="apply-closed"');
    expect(html).not.toContain('data-testid="apply-in-site"');
    await islandReady(page, 'mount-job-detail');
    await expect(page.getByTestId('apply-closed')).toBeVisible();
    await expect(page.getByTestId('apply-in-site')).toHaveCount(0);
    await expect(page.getByRole('group', { name: /Closed, closes 29 Nov/ })).toBeVisible();
  });

  test('the verified-employer badge shows on a verified employer and is absent otherwise', async ({ page }) => {
    await page.clock.setFixedTime(new Date(NOW));
    await mockBackends(page);
    const res = await page.goto(`/jobs/${HIRE_SLUG}/`);
    expect(res?.status()).toBe(200);
    expect(await res!.text()).toContain('data-testid="verified-employer-badge"');
    await islandReady(page, 'mount-job-detail');
    await expect(page.getByTestId('verified-employer-badge')).toHaveText(/Verified employer/);
    await expect(page.getByTestId('verified-employer-badge')).toHaveAttribute(
      'title',
      /Stawi CV verified this employer/
    );

    await page.goto(`/jobs/${JOB.slug}/`);
    await islandReady(page, 'mount-job-detail');
    await expect(page.getByTestId('verified-employer-badge')).toHaveCount(0);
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
