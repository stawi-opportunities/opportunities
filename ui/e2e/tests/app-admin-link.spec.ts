import { expect, test, type Page, type Route } from '@playwright/test';
import { API, ISSUER, mockBackends } from '../support/mock';
import { candidateState, signIn } from '../support/session';

// The header's profile widget offers "Admin settings" to owners and admins
// (token roles) and nothing of it to a seeker. It opens the floating admin
// panel (@stawi/admin in panel mode) over the page; a #stawi-admin link opens
// it too. The /admin/ console is still served (admin.spec.ts): the dashboard
// links owners, admins and moderators to its "Posts to review", and owners
// and admins to the whole "Operator console".

test.describe.configure({ timeout: 60_000 });
test.use({ viewport: { width: 1280, height: 900 } });

const PARTITION = 'd7gi6lkpf2t67dlsqreg';

const MANIFESTS = [
  {
    schemaVersion: 1,
    service: 'service_tenancy',
    audiencePath: '/tenancy',
    wizards: [
      {
        id: 'partition',
        title: 'Partition',
        scope: 'PARTITION',
        check: { procedure: '/tenancy.v1.TenancyService/CheckPartitionSetup' },
        steps: [
          {
            id: 'details',
            title: 'Details',
            load: { procedure: '/tenancy.v1.TenancyService/GetPartition' },
            save: { procedure: '/tenancy.v1.TenancyService/UpdatePartition' },
            fields: [
              { path: 'name', type: 'TEXT', required: true },
              { path: 'description', type: 'TEXT' },
            ],
          },
        ],
      },
    ],
  },
  {
    schemaVersion: 1,
    service: 'service_opportunities',
    audiencePath: '/opportunities',
    wizards: [{ id: 'stawi_cv', title: 'Stawi CV', scope: 'PARTITION', steps: [] }],
  },
];

const cors = {
  'access-control-allow-origin': '*',
  'access-control-allow-headers': '*',
  'access-control-allow-methods': 'GET, POST, OPTIONS',
};

/** The tenancy RPCs the panel calls, answered from fixtures. */
async function tenancyApi(route: Route) {
  if (route.request().method() === 'OPTIONS') return route.fulfill({ status: 204, headers: cors });
  const rpc = new URL(route.request().url()).pathname.split('/').pop();
  const json = (body: unknown) => route.fulfill({ status: 200, headers: cors, json: body });
  switch (rpc) {
    case 'ListAdminManifests':
      return json({ manifests: MANIFESTS });
    case 'ListServiceNamespaces':
      return json({ data: [] });
    case 'GetPartition':
      return json({ data: { id: PARTITION, name: 'Stawi CV', description: 'Jobs across Africa', version: 1, properties: {} } });
    case 'CheckPartitionSetup':
      return json({ result: { state: 'INCOMPLETE', message: 'Add a primary colour' } });
    default:
      return route.fulfill({ status: 404, headers: cors, json: { code: 'unimplemented', message: rpc } });
  }
}

async function routes(page: Page) {
  await page.route(`${API}/profile/public/user/info`, (r) =>
    r.fulfill({
      status: 200,
      headers: { 'access-control-allow-origin': '*' },
      json: { sub: 'cand-1', name: 'Amina W', email: 'amina@example.test', contacts: [] },
    }),
  );
  await page.route(`${API}/tenancy/**`, tenancyApi);
}

async function openProfileMenu(page: Page) {
  await page.getByRole('button', { name: 'Open profile menu' }).click();
  // The card has loaded once the name shows.
  await expect(page.getByText('Amina W', { exact: true })).toBeVisible();
}

const panel = (page: Page) => page.getByRole('dialog', { name: 'Admin settings' });

test('an admin opens the admin settings panel from the profile menu', async ({ page }) => {
  await signIn(page, candidateState({ roles: ['admin'] }), '/dashboard/', '/dashboard/', routes);
  await openProfileMenu(page);
  await page.getByRole('button', { name: 'Admin settings' }).click();

  await expect(panel(page)).toBeVisible();
  const nav = panel(page).getByRole('navigation', { name: 'Settings sections' });
  await expect(nav.getByRole('button')).toHaveText([
    'General',
    'Members & permissions',
    'Authentication',
    'Payments',
    'Notifications',
    'Other settings',
  ]);
  // General holds the partition wizard; the URL follows the open section.
  await expect(panel(page).getByRole('button', { name: 'Partition' })).toBeVisible();
  await expect(panel(page).getByText('Add a primary colour')).toBeVisible();
  await expect(page).toHaveURL(/\/dashboard\/#stawi-admin$/);

  await nav.getByRole('button', { name: 'Other settings' }).click();
  await expect(panel(page).getByRole('button', { name: 'Stawi CV' })).toBeVisible();
  await expect(page).toHaveURL(/#stawi-admin\/other$/);

  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await expect(page).toHaveURL(/\/dashboard\/$/);
});

const CONSOLE_LINKS = [
  { role: 'owner', who: 'an owner', console: true },
  { role: 'admin', who: 'an admin', console: true },
  { role: 'moderator', who: 'a moderator', console: false },
];
for (const { role, who, console } of CONSOLE_LINKS) {
  test(`${who} gets Posts to review${console ? ' and the Operator console' : ' only'}`, async ({ page }) => {
    await signIn(page, candidateState({ roles: [role] }), '/dashboard/', '/dashboard/', routes);
    const review = page.getByRole('link', { name: 'Posts to review' });
    await expect(review).toBeVisible();
    await expect(review).toHaveAttribute('href', '/admin/jobs?review=posts');
    const operator = page.getByRole('link', { name: 'Operator console' });
    if (console) await expect(operator).toHaveAttribute('href', '/admin/');
    else await expect(operator).toHaveCount(0);
  });
}

test('a #stawi-admin link opens the panel at its section', async ({ page }) => {
  await signIn(page, candidateState({ roles: ['owner'] }), '/dashboard/', '/dashboard/', routes);
  await page.goto('/dashboard/#stawi-admin/payments');
  await expect(panel(page)).toBeVisible();
  await expect(panel(page).getByRole('button', { name: 'Payments', exact: true })).toHaveAttribute(
    'aria-current',
    'page',
  );
  await expect(panel(page).getByText('Nothing to configure here yet.')).toBeVisible();
});

test('a seeker gets no Admin settings and no panel', async ({ page }) => {
  await signIn(page, candidateState(), '/dashboard/', '/dashboard/', routes);
  await openProfileMenu(page);
  await expect(page.getByRole('button', { name: /sign out|log out/i })).toBeVisible();
  // The widget reads the token's roles asynchronously after the card shows,
  // so absence is checked over a window (the admin test above shows the
  // item well within it), not once.
  const item = page.getByRole('button', { name: 'Admin settings' });
  for (let i = 0; i < 5; i++) {
    await expect(item).toHaveCount(0);
    await page.waitForTimeout(200);
  }
  await expect(page.getByRole('link', { name: 'Posts to review' })).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Operator console' })).toHaveCount(0);
  await page.goto('/dashboard/#stawi-admin');
  await page.waitForTimeout(1000);
  await expect(panel(page)).toHaveCount(0);
});

test.describe('signed-out panel link', () => {
  test.describe.configure({ mode: 'serial' });
  test('starts sign-in exactly once, back to the dashboard panel; Back from sign-in does not loop', async ({ page }) => {
    await mockBackends(page);
    const auths: URL[] = [];
    page.on('request', (r) => {
      const u = new URL(r.url());
      if (u.origin === ISSUER && u.pathname === '/oauth2/auth') auths.push(u);
    });
    await page.goto('/jobs/?q=nurse#stawi-admin');
    await page.waitForURL((u) => u.origin === ISSUER, { timeout: 20_000 });
    expect(auths).toHaveLength(1);

    // Back from the sign-in page reloads the page (its URL was swapped to the
    // return target as sign-in started): no second sign-in.
    await page.goBack({ waitUntil: 'load' });
    await expect(page).toHaveURL(/^http:\/\/(127\.0\.0\.1|localhost)[^#]*#stawi-admin$/);
    await page.waitForTimeout(1500);
    expect(auths).toHaveLength(1);
    // Sign-in will come back to the dashboard with the panel's hash.
    const back = await page.evaluate(() => sessionStorage.getItem('stawi.login.returnHash'));
    expect(JSON.parse(back ?? '{}')).toEqual({ path: '/dashboard/', hash: '#stawi-admin' });
  });
});

// Review screenshots: ADMIN_PANEL_SHOTS=<dir> npx playwright test app-admin-link
test.describe('screenshots', () => {
  test.skip(!process.env.ADMIN_PANEL_SHOTS, 'set ADMIN_PANEL_SHOTS to a directory');
  test.use({ deviceScaleFactor: 2 });
  for (const [name, viewport, hash] of [
    ['desktop', { width: 1280, height: 860 }, '#stawi-admin/general'],
    ['phone', { width: 390, height: 844 }, '#stawi-admin'],
  ] as const) {
    test(`panel at ${name} width`, async ({ page }) => {
      await page.setViewportSize(viewport);
      await signIn(page, candidateState({ roles: ['owner'] }), '/dashboard/', '/dashboard/', routes);
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await page.goto(`/dashboard/${hash}`);
      await expect(panel(page)).toBeVisible();
      if (name === 'desktop') await expect(panel(page).getByText('Add a primary colour')).toBeVisible();
      await page.screenshot({ path: `${process.env.ADMIN_PANEL_SHOTS}/stawicv-${name}.png` });
    });
  }
});
