import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { mockAdminApi, type AdminMock } from '../support/admin';

// Crawl control in the admin: onboarding a source with a dry run, runtime
// settings (confirm gates, validation, conflicts) and the audit log.

async function signInAdmin(page: Page): Promise<AdminMock> {
  await mockBackends(page);
  await mockIdp(page, { roles: ['admin'] });
  const mock = await mockAdminApi(page);
  await page.goto('/admin/');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.waitForResponse((r) => r.url().endsWith('/oauth2/token'));
  await page.waitForFunction(() => !/[?&]code=/.test(location.search) || document.querySelector('h1'));
  await page.goto('/admin/');
  await expect(page.getByText('Recently seen jobs')).toBeVisible();
  return mock;
}

async function noSideScroll(page: Page) {
  const { scroll, width } = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth,
    width: window.innerWidth,
  }));
  expect(scroll).toBeLessThanOrEqual(width);
}

test('add a source: dry-run verify, create, verify and approve', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/sources/new');
  await expect(page.getByRole('heading', { level: 1, name: 'Add source' })).toBeVisible();

  await page.getByLabel('Board URL').fill('https://careers.example.org');
  await page.getByLabel('Crawl engine').selectOption('generic_html');
  await page.getByLabel(/^Listing path/).fill('/jobs');
  await page.getByLabel('Country').fill('ke');

  await page.getByRole('button', { name: 'Dry-run verify' }).click();
  const report = page.getByTestId('dry-run-report');
  await expect(report.getByText('Listings found')).toBeVisible();
  await expect(report.getByText('Field Officer, Nakuru')).toBeVisible();
  await expect(report.getByRole('meter', { name: 'Country completeness' })).toHaveAttribute('aria-valuenow', '50');
  await expect(report.getByText('missing_apply_url × 2')).toBeVisible();
  const dry = mock.calls.find((c) => c.path === '/admin/sources/dry-run');
  expect(dry?.body).toMatchObject({ type: 'generic_html', base_url: 'https://careers.example.org', listing_path: '/jobs', country: 'KE', pages: 2 });
  await noSideScroll(page);

  // Editing the form marks the report stale.
  await page.getByLabel('Language').fill('sw');
  await expect(page.getByText('The form changed since this dry run.')).toBeVisible();
  await page.getByLabel('Language').fill('en');

  await page.getByRole('button', { name: 'Create source' }).click();
  await expect(page).toHaveURL(/\/admin\/sources\/src_e2e_new$/);
  const created = mock.calls.find((c) => c.method === 'POST' && c.path === '/admin/sources');
  expect(created?.body).toMatchObject({ type: 'generic_html', base_url: 'https://careers.example.org', country: 'KE', kinds: ['job'] });
  await expect(page.getByText(/^Next:/)).toBeVisible();

  // Dry run of the saved source.
  await page.getByRole('button', { name: 'Dry run', exact: true }).click();
  await expect(page.getByTestId('dry-run-report').getByText('Data Analyst')).toBeVisible();
  expect(mock.calls.some((c) => c.path === '/admin/sources/src_e2e_new/dry-run')).toBe(true);
  await noSideScroll(page);

  await page.getByRole('button', { name: 'Verify' }).click();
  await page.getByRole('button', { name: 'Approve' }).click();
  await expect(page.locator('header').getByText('active', { exact: true })).toBeVisible();
  expect(mock.calls.some((c) => c.path === '/admin/sources/src_e2e_new/approve')).toBe(true);

  // An edit's reason travels in the PUT body.
  await page.getByRole('button', { name: 'Settings', exact: true }).click();
  await page.getByLabel('Reason').fill('renamed by the board');
  await page.getByRole('button', { name: 'Save settings' }).click();
  await expect(page.getByText('Settings saved')).toBeVisible();
  const edit = mock.calls.find((c) => c.method === 'PUT' && c.path === '/admin/sources/src_e2e_new');
  expect(edit?.body).toMatchObject({ reason: 'renamed by the board', country: 'KE' });

  // A reason typed in the dialog travels in the POST body.
  await page.getByRole('button', { name: 'Stop' }).click();
  await page.getByRole('dialog').getByLabel(/^Reason/).fill('board moved to a new domain');
  await page.getByRole('dialog').getByRole('button', { name: 'Stop' }).click();
  await expect(page.locator('header').getByText('disabled', { exact: true })).toBeVisible();
  expect(mock.calls.find((c) => c.path === '/admin/sources/src_e2e_new/stop')?.body).toEqual({ reason: 'board moved to a new domain' });

  // A DELETE carries it in the query.
  await page.getByRole('button', { name: 'Delete' }).click();
  await page.getByRole('dialog').getByLabel(/^Reason/).fill('duplicate of src_other');
  await page.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  await expect(page).toHaveURL(/\/admin\/sources$/);
  const del = mock.calls.find((c) => c.method === 'DELETE' && c.path === '/admin/sources/src_e2e_new');
  expect(del?.query.get('reason')).toBe('duplicate of src_other');
  expect(del?.body).toBeUndefined();

  // The reason never rides in a header.
  expect(mock.calls.filter((c) => 'x-admin-reason' in c.headers)).toEqual([]);
});

test('crawl settings: confirm gate, validation, conflict, and the audit log', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Crawl settings' })).toBeVisible();
  await noSideScroll(page);

  // Effective state and apply badges.
  const mode = page.locator('form[data-setting="how_to_apply.unpeeled_mode"]');
  await expect(mode.getByTestId('effective')).toContainText('Uses the deploy value of HOW_TO_APPLY_UNPEELED_MODE, or the default hold');
  await expect(mode.getByText('Applies live (≤30s)')).toBeVisible();
  await expect(page.locator('form[data-setting="crawl.host_interval"]').getByText('Applies on next restart')).toBeVisible();
  await expect(page.locator('form[data-setting="how_to_apply.backfill_limit"]').getByTestId('effective')).toContainText(
    'Override: 40 by prof_other'
  );

  // A confirm-gated switch: cancel sends nothing.
  await mode.getByLabel('Unpeeled listing text').selectOption('publish');
  await mode.getByRole('button', { name: 'Save' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('paywalled how-to-apply instructions');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();
  expect(mock.calls.filter((c) => c.method === 'PUT')).toHaveLength(0);

  // Confirm sends confirm:true with the reason.
  await mode.getByRole('button', { name: 'Save' }).click();
  await dialog.getByLabel(/^Reason/).fill('peel backlog cleared');
  await dialog.getByRole('button', { name: 'Change it' }).click();
  await expect(mode.getByTestId('effective')).toContainText('Override: publish by prof_e2e_recruiter');
  const put = mock.calls.find((c) => c.method === 'PUT' && c.path === '/admin/settings/how_to_apply.unpeeled_mode');
  expect(put?.body).toEqual({ value: 'publish', expected_version: 0, confirm: true, reason: 'peel backlog cleared' });

  // Client-side bounds: no request for an out-of-range value.
  const limit = page.locator('form[data-setting="how_to_apply.backfill_limit"]');
  const limitInput = limit.getByLabel('Backfill rows per tick', { exact: true });
  await limitInput.fill('999');
  await expect(limit.getByRole('alert')).toHaveText('Must be at most 200.');
  await expect(limit.getByRole('button', { name: 'Save' })).toBeDisabled();

  // The server's 400 message is shown verbatim (its bound tightened since the page loaded).
  mock.serverMax['how_to_apply.backfill_limit'] = 100;
  await limitInput.fill('150');
  await limit.getByRole('button', { name: 'Save' }).click();
  await expect(limit.getByRole('alert')).toHaveText('how_to_apply.backfill_limit: 150 is above the maximum 100');

  // Someone else saved meanwhile: 409, reload, told so.
  mock.changeElsewhere('how_to_apply.backfill_limit', '60');
  await limitInput.fill('80');
  await limit.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText(/was changed by someone else/)).toBeVisible();
  await expect(limit.getByTestId('effective')).toContainText('Override: 60 by prof_other');
  await expect(limitInput).toHaveValue('60');

  // Duration settings take Go durations.
  const grace = page.locator('form[data-setting="reconcile.grace"]');
  await grace.getByLabel('Grace period', { exact: true }).fill('2 days');
  await expect(grace.getByRole('alert')).toContainText('Enter a duration');
  await grace.getByLabel('Grace period', { exact: true }).fill('72h');
  await grace.getByRole('button', { name: 'Save' }).click();
  await expect(grace.getByTestId('effective')).toContainText('Override: 72h');

  // The audit log lists the confirmed switch with its reason and diff.
  await page.goto('/admin/audit');
  await expect(page.getByRole('heading', { level: 1, name: 'Audit log' })).toBeVisible();
  const entry = page.getByTestId('audit-entry').filter({ hasText: 'how_to_apply.unpeeled_mode' });
  await expect(entry.getByText('setting.update')).toBeVisible();
  await expect(entry.getByText('“peel backlog cleared”')).toBeVisible();
  await expect(entry.getByLabel('after').first()).toHaveText('publish');
  await expect(page.getByTestId('audit-entry')).toHaveCount(2);
  await noSideScroll(page);

  // Filtering by resource narrows the list.
  await page.getByLabel('Resource id').fill('reconcile.grace');
  await page.getByRole('button', { name: 'Filter' }).click();
  await expect(page).toHaveURL(/resource_id=reconcile.grace/);
  await expect(page.getByTestId('audit-entry')).toHaveCount(1);
  expect(mock.stray).toEqual([]);
});

test('crawl settings: restart knobs, server-asked confirmation and reset wording', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/settings');
  await expect(page.getByRole('heading', { level: 1, name: 'Crawl settings' })).toBeVisible();

  // A restart knob shows what the process loaded at start-up and the override still waiting for a restart.
  const spacing = page.locator('form[data-setting="crawl.host_interval"]');
  await expect(spacing.getByTestId('in-force')).toHaveText('In force: crawler 1s (2 pods, since start-up) · override 2s applies after restart');
  // A live knob keeps the plain wording.
  const fraction = page.locator('form[data-setting="reconcile.max_fraction"]');
  await expect(fraction.getByTestId('in-force')).toHaveText('In force: worker 0.3');
  await expect(spacing.getByTestId('disagree')).toHaveCount(0);

  // Pods of one component disagree mid-rollout: said plainly.
  const slice = page.locator('form[data-setting="crawl.slice_pages"]');
  await expect(slice.getByTestId('disagree')).toHaveText('crawler pods disagree: 2, 4 — a rollout may be in progress');
  await expect(slice.getByTestId('in-force')).toHaveText('In force: crawler 2 / 4 (2 pods)');

  // The confirm rule reads with the server's wording.
  await expect(page.locator('form[data-setting="reconcile.max_rows"]').getByTestId('confirm-when')).toHaveText(
    'Asks for confirmation when set to 0 (no limit).'
  );

  // A knob that is not a bulk switch: the server still asks to confirm loosening it.
  await expect(fraction.getByTestId('confirm-when')).toHaveText('Asks for confirmation when set above the default (0.3).');
  await fraction.getByLabel('Breaker: largest share hidden', { exact: true }).fill('0.6');
  await fraction.getByLabel(/^Reason for/).fill('board relaunch expected');
  await fraction.getByRole('button', { name: 'Save' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('This value loosens Breaker: largest share hidden beyond its default (0.3).');
  await expect(dialog).not.toContainText('resend with confirm');
  await dialog.getByRole('button', { name: 'Change it' }).click();
  await expect(fraction.getByTestId('effective')).toContainText('Override: 0.6 by prof_e2e_recruiter');
  const puts = mock.calls.filter((c) => c.method === 'PUT' && c.path === '/admin/settings/reconcile.max_fraction');
  expect(puts.map((c) => c.body)).toEqual([
    { value: '0.6', expected_version: 0, reason: 'board relaunch expected' },
    { value: '0.6', expected_version: 0, confirm: true, reason: 'board relaunch expected' },
  ]);

  // Reset names both the deploy env var and the default.
  const limit = page.locator('form[data-setting="how_to_apply.backfill_limit"]');
  await limit.getByRole('button', { name: 'Reset' }).click();
  await expect(dialog).toContainText(
    'After the reset the deploy env value of HOW_TO_APPLY_BACKFILL_LIMIT applies, or the default 25; the api cannot see the env value.'
  );
  await dialog.getByLabel(/^Reason/).fill('back to deploy value');
  await dialog.getByRole('button', { name: 'Reset' }).click();
  await expect(limit.getByTestId('effective')).toContainText('Uses the deploy value of HOW_TO_APPLY_BACKFILL_LIMIT');
  const del = mock.calls.find((c) => c.method === 'DELETE' && c.path === '/admin/settings/how_to_apply.backfill_limit');
  expect(del?.query.get('reason')).toBe('back to deploy value');
  expect(del?.query.get('confirm')).toBeNull();

  // Resetting a safety knob: the server always asks (it cannot see the env
  // fallback), so the dialog is that confirmation and the one DELETE carries it.
  await fraction.getByRole('button', { name: 'Reset' }).click();
  await expect(dialog).toContainText(
    'After the reset the deploy env value of RECONCILE_MAX_FRACTION applies, or the default 0.3; the api cannot see the env value.'
  );
  await dialog.getByRole('button', { name: 'Reset' }).click();
  await expect(fraction.getByTestId('effective')).toContainText('Uses the deploy value of RECONCILE_MAX_FRACTION');
  const fdel = mock.calls.filter((c) => c.method === 'DELETE' && c.path === '/admin/settings/reconcile.max_fraction');
  expect(fdel).toHaveLength(1);
  expect(fdel[0]!.query.get('confirm')).toBe('true');

  expect(mock.calls.filter((c) => 'x-admin-reason' in c.headers)).toEqual([]);
  // Every admin call went to the gateway's /opportunities/admin/* prefix.
  expect(mock.stray).toEqual([]);
  await noSideScroll(page);
});

test('navigation reaches settings, operations and audit', async ({ page, viewport }) => {
  await signInAdmin(page);
  const phone = (viewport?.width ?? 0) < 768;
  for (const [name, heading] of [
    ['Crawl settings', 'Crawl settings'],
    ['Operations', 'Operations'],
    ['Audit log', 'Audit log'],
  ] as const) {
    if (phone) await page.getByRole('button', { name: 'Menu' }).click();
    await page.getByRole('navigation', { name: 'Admin sections' }).getByRole('link', { name }).click();
    await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
    await noSideScroll(page);
    await page.waitForLoadState('networkidle');
    const r = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']).analyze();
    const blocking = r.violations
      .filter((v) => v.impact === 'serious' || v.impact === 'critical')
      .flatMap((v) => v.nodes.map((n) => `${name}: ${v.id}: ${n.target.join(' ')}`));
    expect(blocking).toEqual([]);
  }
});

test('operations: retire only after a matching dry run; breakers release behind a confirmation', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/operations');
  await expect(page.getByRole('heading', { level: 1, name: 'Operations' })).toBeVisible();

  const apply = page.getByRole('button', { name: 'Apply', exact: true });
  await expect(apply).toBeDisabled();
  await page.getByRole('button', { name: 'Dry run', exact: true }).click();
  const result = page.getByTestId('refanout-result');
  await expect(result.getByText('Would retire')).toBeVisible();
  await expect(result).toContainText('17');
  await expect(apply).toBeEnabled();

  // Different parameters need their own dry run.
  await page.getByLabel('Kind').fill('scholarship');
  await expect(apply).toBeDisabled();
  await page.getByLabel('Kind').fill('job');
  await expect(apply).toBeEnabled();

  await apply.click();
  await expect(page.getByRole('dialog')).toContainText('reported 17 matches affected');
  await page.getByRole('dialog').getByRole('button', { name: 'Retire' }).click();
  await expect(result.getByText('Applied')).toBeVisible();
  const calls = mock.calls.filter((c) => c.path === '/admin/ops/refanout');
  expect(calls.map((c) => [c.query.get('dry_run'), c.query.get('confirm'), c.query.get('retire'), c.query.get('kind')])).toEqual([
    ['true', null, 'true', 'job'],
    [null, 'true', 'true', 'job'],
  ]);
  await page.getByRole('button', { name: 'Continue from next page' }).click();
  await expect(page.getByLabel(/^Start after listing id/)).toHaveValue('opp_50');
  await expect(apply).toBeDisabled();

  // Expiry release is off while expiry mode is not enforce.
  await expect(page.getByText('Release is off while expiry mode is dry_run.')).toBeVisible();
  await expect(page.getByRole('region', { name: 'Expiry preview' }).getByRole('button', { name: 'Release' })).toBeDisabled();

  // Reconcile release asks first and sends confirm and reason.
  await page.getByRole('region', { name: 'Parked reconciles' }).getByRole('button', { name: 'Release' }).click();
  await page.getByRole('dialog').getByLabel(/^Reason/).fill('board relaunched');
  await page.getByRole('dialog').getByRole('button', { name: 'Release' }).click();
  await expect(page.getByText('Reconcile released')).toBeVisible();
  expect(mock.calls.find((c) => c.path === '/admin/ops/catalog-commands/cmd1/release')?.body).toEqual({ confirm: true, reason: 'board relaunched' });
  await noSideScroll(page);
});

test('operations: closed sources list, and release takes them down only behind a confirmation', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/operations');
  const closed = page.getByRole('region', { name: 'Closed sources' });
  const row = (id: string) => closed.getByRole('row').filter({ has: page.getByRole('link', { name: id }) });

  await expect(row('src_closed_board')).toContainText('opted out');
  await expect(row('src_closed_board')).toContainText('132 of 140 active');
  await expect(row('src_closed_busy')).toContainText('authorization pending');
  await expect(row('src_closed_huge')).toContainText('terms withdrawn');
  await expect(row('src_closed_huge')).toContainText('closed to the crawler');
  await expect(closed.getByRole('link', { name: 'src_closed_board' })).toHaveAttribute('href', /\/sources\/src_closed_board$/);

  const releases = () => mock.calls.filter((c) => c.path.startsWith('/admin/ops/expiry/closed/'));

  // Cancel sends nothing.
  await row('src_closed_board').getByRole('button', { name: 'Release' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Takes down 132 listings of src_closed_board (last seen before it closed). Cannot be undone from here.');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();
  expect(releases()).toEqual([]);

  // A busy source refuses with a clear message.
  await row('src_closed_busy').getByRole('button', { name: 'Release' }).click();
  await dialog.getByRole('button', { name: 'Take them down' }).click();
  await expect(page.getByTestId('closed-refusal')).toHaveText('An expiry sweep is running on this source; nothing was released. Retry in a minute.');

  // Too many stale listings refuses too.
  await row('src_closed_huge').getByRole('button', { name: 'Release' }).click();
  await dialog.getByRole('button', { name: 'Take them down' }).click();
  await expect(page.getByTestId('closed-refusal')).toHaveText('This source has more than 10000 stale listings; nothing was released. Contact engineering.');

  // Confirming sends confirm and the reason in the body, toasts the count and refreshes.
  await row('src_closed_board').getByRole('button', { name: 'Release' }).click();
  await dialog.getByLabel(/^Reason/).fill('the site asked us to stop');
  await dialog.getByRole('button', { name: 'Take them down' }).click();
  await expect(page.getByText('132 listings of src_closed_board taken down')).toBeVisible();
  await expect(row('src_closed_board')).toHaveCount(0);
  expect(releases().map((c) => [c.path, c.body])).toEqual([
    ['/admin/ops/expiry/closed/src_closed_busy/release', { confirm: true, reason: '' }],
    ['/admin/ops/expiry/closed/src_closed_huge/release', { confirm: true, reason: '' }],
    ['/admin/ops/expiry/closed/src_closed_board/release', { confirm: true, reason: 'the site asked us to stop' }],
  ]);
  await noSideScroll(page);
});

test('opt-outs: a site that asked us to stop is added with who asked, stopping its sources, and can be removed', async ({ page }) => {
  const mock = await signInAdmin(page);
  await page.goto('/admin/opt-outs');
  await expect(page.getByRole('heading', { level: 1, name: 'Opt-outs' })).toBeVisible();
  await expect(page.getByText('No site has asked us to stop.')).toBeVisible();

  const add = page.getByRole('button', { name: 'Add and stop its sources' });
  await page.getByLabel('Match').selectOption('brand');
  await page.getByLabel('Site').fill('Jobberman');
  await expect(add).toBeDisabled();
  await page.getByLabel('Who asked, and how').fill("Email from Jobberman's legal team");
  await page.getByLabel(/^Asked on/).fill('2026-12-08');
  await add.click();
  await expect(page.getByText('Added. 1 source stopped.')).toBeVisible();
  const posted = mock.calls.find((c) => c.method === 'POST' && c.path === '/admin/opt-outs');
  expect(posted?.body).toEqual({ kind: 'brand', value: 'Jobberman', requested_at: '2026-12-08', reason: "Email from Jobberman's legal team" });

  const table = page.getByRole('region', { name: 'Opt-out list' });
  await expect(table.getByRole('row').filter({ hasText: 'jobberman' })).toContainText('2026-12-08');
  await noSideScroll(page);

  await table.getByRole('button', { name: 'Remove' }).click();
  await page.getByRole('dialog').getByLabel(/^Reason/).fill('Jobberman allowed us again');
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(page.getByText('No site has asked us to stop.')).toBeVisible();
  const removed = mock.calls.find((c) => c.method === 'DELETE' && c.path === '/admin/opt-outs/oo1');
  expect(removed?.query.get('reason')).toBe('Jobberman allowed us again');
});
