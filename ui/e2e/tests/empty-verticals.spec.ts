import { expect, test } from '../support/test';
import { API, mockBackends } from '../support/mock';

// Scholarships, tenders, funding and deals are promoted (home "More than
// jobs", /categories/, the footer) only while they have live listings, and
// come back by themselves once they do (GET /api/stats kinds).
async function withKinds(page: import('@playwright/test').Page, kinds: Record<string, number>) {
  await mockBackends(page);
  await page.route(`${API}/opportunities/api/stats*`, (route) =>
    route.fulfill({
      json: { total_jobs: kinds.job ?? 0, total_companies: 1, countries: 1, kinds },
    })
  );
}

const footerLink = (page: import('@playwright/test').Page, name: string) =>
  page.getByRole('contentinfo').getByRole('link', { name, exact: true });

test('only jobs live: no empty vertical is promoted anywhere', async ({ page }) => {
  await withKinds(page, { job: 40 });
  await page.goto('/');
  await expect(page.locator('html')).toHaveAttribute('data-live-kinds', 'job');
  await expect(page.getByRole('heading', { name: 'More than jobs.' })).toBeHidden();
  for (const name of ['Scholarships', 'Tenders', 'Funding', 'Deals']) {
    await expect(footerLink(page, name)).toBeHidden();
  }
  await expect(footerLink(page, 'All jobs')).toBeVisible();

  await page.goto('/categories/');
  await expect(page.getByRole('heading', { name: 'More than jobs' })).toBeHidden();
});

test('a vertical with listings is promoted, the empty ones are not', async ({ page }) => {
  await withKinds(page, { job: 40, scholarship: 3 });
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'More than jobs.' })).toBeVisible();
  const more = page.locator('section[aria-labelledby="more-h"]');
  await expect(more.getByRole('link', { name: /Scholarships/ })).toBeVisible();
  await expect(more.getByRole('link', { name: /Tenders/ })).toBeHidden();
  await expect(footerLink(page, 'Scholarships')).toBeVisible();
  await expect(footerLink(page, 'Deals')).toBeHidden();
});

test('the answer is reused before first paint on the next page', async ({ page }) => {
  await withKinds(page, { job: 40, tender: 2 });
  await page.goto('/');
  await expect(footerLink(page, 'Tenders')).toBeVisible();
  let asked = 0;
  page.on('request', (r) => {
    if (r.url().includes('/api/stats')) asked++;
  });
  await page.goto('/about/');
  await expect(page.locator('html')).toHaveAttribute('data-live-kinds', 'job tender any');
  await expect(footerLink(page, 'Tenders')).toBeVisible();
  expect(asked).toBe(0);
});
