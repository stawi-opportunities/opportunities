import { expect as baseExpect, test } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { candidateState, signIn } from '../support/session';

// Link-out to other job boards: plain outbound links, never fetched by the
// site, never in sitemaps or JobPosting data.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });
test.use({ deviceScaleFactor: 2 });

const BOARD_HOSTS = /brightermonday|fuzu\.com|jobberman|linkedin\.com|indeed\.com|zoomtanzania|greatugandajobs|jobinrwanda|ethiojobs|geezjobs|oneacrefund/;
const SHOTS = process.env.LINKOUT_SHOTS || '';

test('no hits: the same search is offered on boards serving the place typed', async ({ page }) => {
  await mockBackends(page);
  const requested: string[] = [];
  page.on('request', (r) => requested.push(r.url()));
  await page.goto('/search/?q=dereva&l=Nairobi');
  await expect(page.getByTestId('search-no-results')).toBeVisible();
  const box = page.getByTestId('external-boards');
  await expect(box.getByRole('heading')).toHaveText('More “dereva” jobs in Nairobi on other sites');
  const bm = box.getByRole('link', { name: /^BrighterMonday/ });
  await expect(bm).toHaveAttribute('href', 'https://www.brightermonday.co.ke/jobs?q=dereva&where=Nairobi');
  await expect(bm).toHaveAttribute('target', '_blank');
  await expect(bm).toHaveAttribute('rel', /nofollow/);
  // Kenya's boards only.
  await expect(box.getByRole('link', { name: /^Jobberman/ })).toHaveCount(0);
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/linkout-search-empty-mobile.png`, fullPage: true });
  // Nothing on the page ever loads from a board.
  expect(requested.filter((u) => BOARD_HOSTS.test(new URL(u).hostname))).toEqual([]);
});

test('few hits: offered under the list; never inside JobPosting data', async ({ page }) => {
  await mockBackends(page);
  await page.goto('/search/?q=nurse&country=UG');
  await expect(page.getByTestId('external-boards').getByRole('link', { name: /^BrighterMonday/ })).toHaveAttribute(
    'href',
    'https://www.brightermonday.co.ug/jobs?q=nurse'
  );
  const ld = await page.locator('script[type="application/ld+json"]').allTextContents();
  expect(ld.join('\n')).not.toMatch(BOARD_HOSTS);
});

test('sitemaps list no board links', async ({ request }) => {
  const index = await request.get('/sitemap.xml');
  expect(index.ok()).toBe(true);
  expect(await index.text()).not.toMatch(BOARD_HOSTS);
});

test('matches page: boards for the saved country and town, after the profile loads', async ({ page }) => {
  await signIn(
    page,
    candidateState({
      profileFields: { target_job_title: 'Accountant', preferred_countries: ['KE'], preferred_locations: ['Nairobi'] },
    }),
    '/dashboard/'
  );
  const box = page.getByTestId('external-boards');
  await expect(box.getByRole('heading')).toHaveText('More “Accountant” jobs in Nairobi on other sites');
  await expect(box.getByRole('link', { name: /^BrighterMonday/ })).toHaveAttribute(
    'href',
    'https://www.brightermonday.co.ke/jobs?q=Accountant&where=Nairobi'
  );
  const vw = page.viewportSize()?.width ?? 0;
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(vw);
  if (SHOTS) {
    await box.scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${SHOTS}/linkout-matches-mobile.png` });
  }
});

test('matches page: hidden when no country or town is saved', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/');
  await expect(page.getByRole('tabpanel').getByText(/^Match 01:/)).toBeVisible();
  await expect(page.getByTestId('external-boards')).toHaveCount(0);
});
