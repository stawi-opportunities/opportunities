import { expect, test } from '@playwright/test';
import { ISSUER, mockBackends } from '../support/mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, SCHOLARSHIP_SLUG } from '../fixtures/data.mjs';

const JOB = JOBS[0];
const STASH_KEY = 'stawi.auth.redirect.v1';

test.describe('sign-in entry points', () => {
  test('/login/ starts the OIDC flow and returns to the dashboard by default', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/login/');
    await page.waitForURL((u) => u.origin === ISSUER && u.pathname === '/oauth2/auth');
    const auth = new URL(page.url());
    expect(auth.searchParams.get('client_id')).toBe('d7is2kspf2t7cl19qlp0');
    expect(auth.searchParams.get('code_challenge_method')).toBe('S256');
    expect(auth.searchParams.get('redirect_uri')).toMatch(/\/auth\/callback\/$/);

    // sessionStorage survives in-tab navigation: read the stashed returnTo.
    await page.goto('/about/');
    const stash = JSON.parse((await page.evaluate((k) => sessionStorage.getItem(k), STASH_KEY))!);
    expect(stash.returnTo).toBe('/dashboard/');
  });

  test('/login/?next= returns to that page; off-site next is ignored', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/login/?next=${encodeURIComponent(`/jobs/${JOB.slug}/`)}`);
    await page.waitForURL((u) => u.origin === ISSUER);
    await page.goto('/about/');
    let stash = JSON.parse((await page.evaluate((k) => sessionStorage.getItem(k), STASH_KEY))!);
    expect(stash.returnTo).toBe(`/jobs/${JOB.slug}/`);

    await page.goto('/login/?next=' + encodeURIComponent('//evil.example/steal'));
    await page.waitForURL((u) => u.origin === ISSUER);
    await page.goto('/about/');
    stash = JSON.parse((await page.evaluate((k) => sessionStorage.getItem(k), STASH_KEY))!);
    expect(stash.returnTo).toBe('/dashboard/');
  });

  test('/login (no slash) reaches the page instead of a 404', async ({ request }) => {
    const res = await request.get('/login', { maxRedirects: 5 });
    expect(res.status()).toBe(200);
    expect(await res.text()).toMatch(/id="?mount-login"?[ >]/);
  });
});

test.describe('admin SPA', () => {
  for (const path of ['/admin/sources', '/admin/sources/abc123', '/admin/definitions/job/v1']) {
    test(`reloading ${path} serves the admin shell`, async ({ page, request }) => {
      const res = await request.get(path, { maxRedirects: 0 });
      expect(res.status()).toBe(200);
      expect(await res.text()).toMatch(/id="?admin-root"?[ >]/);

      await mockBackends(page);
      await page.goto(path);
      // Signed out: a way in, not a bare "Access denied".
      await expect(page.getByRole('heading', { name: 'Sign in to Stawi Admin' })).toBeVisible();
      await expect(page.getByRole('button', { name: 'Sign in' })).toBeVisible();
    });
  }
});

test.describe('ATS SPA', () => {
  test('nested /ats/ paths serve the ATS shell instead of 404', async ({ request }) => {
    for (const path of ['/ats/', '/ats/jobs/123', '/ats/auth/callback/']) {
      const res = await request.get(path, { maxRedirects: 0 });
      expect(res.status(), path).toBe(200);
    }
  });
});

test.describe('job detail page', () => {
  test('h1 is the title alone, employment type is humanised, related rail hits the API', async ({
    page,
  }) => {
    const calls = await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    const h1 = page.getByRole('heading', { level: 1 });
    await expect(h1).toHaveText(JOB.title);
    await expect(page.getByText('Full-time', { exact: true })).toBeVisible();
    await expect(page.getByText('full_time')).toHaveCount(0);

    const related = page.getByRole('region', { name: 'Similar jobs' });
    await expect(related.getByRole('link')).toHaveCount(2);
    await expect(related.getByText('DAAD Masters Scholarship 2027')).toHaveCount(0);
    expect(calls).toContain(`/opportunities/api/opportunities/${JOB.slug}/related?limit=8`);
  });

  test('no link anywhere on the page points at a redirected listing type', async ({ page }) => {
    await mockBackends(page);
    await page.goto(`/jobs/${JOB.slug}/`);
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
    const bad = await page
      .locator('a[href]')
      .evaluateAll((as) =>
        as
          .map((a) => a.getAttribute('href') || '')
          .filter((h) => /^\/(scholarships|tenders|deals|funding|login)(\/|$)/.test(h) && h !== '/login/')
      );
    expect(bad).toEqual([]);
    void SCHOLARSHIP_SLUG;
  });
});

test.describe('internal links resolve', () => {
  test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'once is enough');

  test('every internal link on key pages answers 200 without a redirect to /search/', async ({
    page,
    request,
  }) => {
    await mockBackends(page);
    const seen = new Set<string>();
    for (const path of ['/?force=1', '/jobs/', `/jobs/${JOB.slug}/`, '/pricing/', '/search/', '/faq/']) {
      await page.goto(path);
      await page.waitForLoadState('networkidle');
      const hrefs = await page.locator('a[href^="/"]').evaluateAll((as) =>
        as.map((a) => (a as HTMLAnchorElement).getAttribute('href')!)
      );
      hrefs.forEach((h) => seen.add(h.split('#')[0]!));
    }
    const failures: string[] = [];
    for (const href of seen) {
      if (!href) continue;
      const res = await request.get(href, { maxRedirects: 0 });
      const loc = res.headers()['location'] ?? '';
      if (res.status() === 301 || res.status() === 302) {
        if (/\/search\/?$/.test(new URL(loc, 'http://x').pathname)) failures.push(`${href} → ${loc}`);
        continue;
      }
      if (res.status() === 308) continue; // trailing-slash canonicalisation
      if (res.status() !== 200) failures.push(`${href} ${res.status()}`);
    }
    expect(failures).toEqual([]);
  });
});
