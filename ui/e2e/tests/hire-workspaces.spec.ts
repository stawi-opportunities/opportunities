import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Browser, type Page } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { hireBackend } from '../support/hire';

// Company workspaces end to end against the stateful ATS stub: a new
// employer signs up, creates the company workspace, invites a teammate;
// the teammate accepts the link and publishes the company's first job.
// The stub enforces what apps/ats does: every employer call names a
// workspace (X-Workspace-Id) the caller is a member of, with the role.

async function open(browser: Browser, baseURL: string | undefined, backend: ReturnType<typeof hireBackend>, sub: string): Promise<Page> {
  // A context of its own per person, with this project's device and base URL.
  const page = await (await browser.newContext({ ...test.info().project.use, baseURL })).newPage();
  await mockBackends(page);
  await mockIdp(page, { sub });
  await backend.install(page);
  return page;
}

test('sign up, create the workspace, invite, accept, first job published', async ({ browser, baseURL }) => {
  const backend = hireBackend({ workspaces: [] });

  // 1. A new employer signs in and has no workspace yet.
  const owner = await open(browser, baseURL, backend, 'prof_kamau');
  await owner.goto('/ats/');
  await owner.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(owner.getByRole('heading', { name: 'Create your company workspace', level: 1 })).toBeVisible();
  await owner.getByRole('button', { name: 'Create workspace' }).click();
  await expect(owner.getByRole('alert')).toHaveText('Enter your company name (at least 2 characters).');
  expect(backend.calls.filter((c) => c.method === 'CreateWorkspace')).toHaveLength(0);

  await owner.getByLabel('Company name').fill('Kamau Hardware');
  await owner.getByRole('button', { name: 'Create workspace' }).click();
  await expect(owner.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  const wsId = backend.workspaces.find((w) => w.name === 'Kamau Hardware')!.id;
  await expect(owner.getByLabel('Company workspace')).toHaveValue(wsId);

  // 2. The owner invites a recruiter, and revokes a mistaken invite.
  await owner.goto('/ats/settings/');
  const team = owner.getByRole('region', { name: 'Members & invites' });
  await expect(team.getByRole('list', { name: 'Members' })).toContainText('You');
  await expect(team.getByRole('list', { name: 'Members' })).toContainText('Owner');
  await team.getByLabel('Email', { exact: true }).fill('not-an-email');
  await team.getByRole('button', { name: 'Send invite' }).click();
  await expect(team.getByRole('alert')).toHaveText('Enter a valid email address.');

  await team.getByLabel('Email', { exact: true }).fill('typo@example.com');
  await team.getByRole('button', { name: 'Send invite' }).click();
  const invites = team.getByRole('list', { name: 'Invites' });
  const typo = invites.getByRole('listitem').filter({ hasText: 'typo@example.com' });
  await expect(typo).toContainText('pending');
  await typo.getByRole('button', { name: 'Revoke' }).click();
  await expect(typo).toContainText('revoked');
  await expect(typo.getByRole('button', { name: 'Revoke' })).toHaveCount(0);

  await team.getByLabel('Email', { exact: true }).fill('wanjiku@example.com');
  // An invite never makes an owner.
  await expect(team.getByLabel('Role', { exact: true }).getByRole('option')).toHaveText(['Recruiter', 'Interviewer']);
  await team.getByLabel('Role', { exact: true }).selectOption('recruiter');
  await team.getByRole('button', { name: 'Send invite' }).click();
  await expect(owner.getByText('Invite sent to wanjiku@example.com.')).toBeVisible();
  await expect(team).toContainText('Only wanjiku@example.com, signed in with that verified email address, can accept it');
  // The link is shown as text to copy, not as a link to open here.
  await expect(team.getByRole('link', { name: /\/ats\/invite\?token=/ })).toHaveCount(0);
  const href = (await team.getByLabel('Invite link').textContent())!.trim();
  expect(backend.calls.filter((c) => c.method === 'InviteMember').pop()).toMatchObject({
    body: { email: 'wanjiku@example.com', role: 'recruiter' },
    workspace: wsId,
    profile: 'prof_kamau',
  });

  // 3. The teammate opens the link signed out, signs in, lands back on the invite and accepts.
  const mate = await open(browser, baseURL, backend, 'prof_wanjiku');
  const invitePath = new URL(href).pathname + new URL(href).search;
  await mate.goto(invitePath);
  // Signed out, the token already leaves the address bar (it waits in the
  // tab's storage through the sign-in round trip).
  await expect(mate).toHaveURL(/\/ats\/invite$/);
  await mate.getByRole('button', { name: 'Sign in to accept the invite' }).click();
  await expect(mate.getByRole('heading', { name: /Join your team/, level: 1 })).toBeVisible();
  // The token is read, then taken out of the address bar and history.
  await expect(mate).toHaveURL(/\/ats\/invite$/);
  await mate.getByRole('button', { name: 'Accept invitation' }).click();
  await expect(mate.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  await expect(mate.getByLabel('Company workspace')).toHaveValue(wsId);

  // 4. The recruiter posts and lists the company's first job, in that workspace.
  await mate.goto('/ats/jobs/');
  await mate.getByRole('button', { name: 'Post a job' }).first().click();
  const dialog = mate.getByRole('dialog', { name: 'Post a job' });
  await dialog.getByLabel('Job title').fill('Store Keeper');
  await dialog.getByLabel('Where').fill('Thika');
  await dialog.getByRole('button', { name: 'Post job' }).click();
  const row = mate.getByRole('list', { name: 'Your jobs' }).getByRole('listitem').filter({ hasText: 'Store Keeper' });
  await row.getByRole('button', { name: /^List on / }).click();
  await expect(row).toContainText('Listed on');
  for (const m of ['CreateJob', 'PublishJob']) {
    expect(backend.calls.find((c) => c.method === m)).toMatchObject({ workspace: wsId, profile: 'prof_wanjiku' });
  }

  // 5. The owner sees the new member; the used link no longer works.
  await owner.reload();
  const members = owner.getByRole('list', { name: 'Members' });
  await expect(members.getByRole('listitem')).toHaveCount(2);
  await expect(members.getByRole('listitem').filter({ hasText: 'wanjiku@example.com' }).getByLabel('Role of wanjiku@example.com')).toHaveValue('recruiter');
  await mate.goto(invitePath);
  await mate.getByRole('button', { name: 'Accept invitation' }).click();
  await expect(mate.getByRole('alert')).toContainText('no longer valid');
});

test('a company profile saves the brand applicants see on jobs', async ({ browser, baseURL }) => {
  const backend = hireBackend();
  const page = await open(browser, baseURL, backend, 'prof_e2e_recruiter');
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  await page.goto('/ats/settings/');
  const panel = page.getByRole('region', { name: 'Company profile' });
  await expect(panel).toBeVisible();
  await expect(panel.getByLabel('Company name')).toHaveValue('Acme Ltd');
  await panel.getByLabel('Company name').fill('Acme Dairies');
  await panel.getByLabel('Logo URL').fill('https://cdn.acme.test/logo.png');
  await panel.getByLabel('Website').fill('https://acme.test');
  await panel.getByLabel('Industry').fill('Dairy');
  await panel.getByLabel('City').fill('Nakuru');
  await panel.getByLabel('Country code').fill('ke');
  await panel.getByLabel('About the company').fill('A farmer-owned dairy co-operative.');
  await panel.getByRole('button', { name: 'Save company profile' }).click();
  await expect(page.getByText('Company profile saved. Your listed jobs now show it.')).toBeVisible();
  const call = backend.calls.find((c) => c.method === 'UpdateCompanyProfile');
  expect(call).toMatchObject({
    workspace: 'ws_1',
    profile: 'prof_e2e_recruiter',
    body: {
      name: 'Acme Dairies',
      logo_url: 'https://cdn.acme.test/logo.png',
      website: 'https://acme.test',
      industry: 'Dairy',
      city: 'Nakuru',
      country: 'KE',
      description: 'A farmer-owned dairy co-operative.',
    },
  });
  // The external image URL is stored as public files media, read back on reload.
  await page.reload();
  await expect(page.getByRole('region', { name: 'Company profile' }).getByLabel('Company name')).toHaveValue('Acme Dairies');
  await expect(page.getByRole('region', { name: 'Company profile' }).getByLabel('Logo URL')).toHaveValue(
    /https:\/\/api\.stawi\.org\/files\/v1\/public\/media\/service_file\/logo-/
  );

  // Employers can also upload a logo file directly.
  await page.getByRole('region', { name: 'Company profile' }).getByLabel('Upload logo file').setInputFiles({
    name: 'brand.png',
    mimeType: 'image/png',
    buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgQIAH8XW5QAAAABJRU5ErkJggg==', 'base64'),
  });
  await expect(page.getByText('Logo uploaded. Your listed jobs will show it.')).toBeVisible();
  const upload = backend.calls.find((c) => c.method === 'UploadCompanyLogo');
  expect(upload).toMatchObject({
    workspace: 'ws_1',
    profile: 'prof_e2e_recruiter',
    body: { filename: 'brand.png', content_type: 'image/png' },
  });
  expect(String(upload?.body.data ?? '').length).toBeGreaterThan(10);
});

test('the company profile shows the employer verification state and badge', async ({ browser, baseURL }) => {
  const backend = hireBackend({
    companyProfiles: {
      ws_1: { verified: true, verification_status: 'verified', verified_at: '2027-01-02T09:00:00Z' },
    },
  });
  const page = await open(browser, baseURL, backend, 'prof_e2e_recruiter');
  await page.goto('/ats/settings/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  const panel = page.getByRole('region', { name: 'Company profile' });
  await expect(panel).toBeVisible();
  const status = panel.getByTestId('employer-verification');
  await expect(status).toContainText('Verified employer');
  await expect(status.getByTestId('verified-employer-badge')).toBeVisible();

  const unverified = hireBackend();
  const page2 = await open(browser, baseURL, unverified, 'prof_e2e_recruiter');
  await page2.goto('/ats/settings/');
  await page2.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page2.getByTestId('employer-verification')).toContainText('Not verified yet');
  await expect(page2.getByTestId('verified-employer-badge')).toHaveCount(0);
});

test('no employer call goes out without the workspace', async ({ browser, baseURL }) => {
  const backend = hireBackend();
  const page = await open(browser, baseURL, backend, 'prof_e2e_recruiter');
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  await page.goto('/ats/jobs/');
  await expect(page.getByRole('heading', { name: 'Jobs', level: 1 })).toBeVisible();
  await page.waitForLoadState('networkidle');
  const employer = backend.calls.filter((c) => !['ListMyWorkspaces', 'CreateWorkspace', 'AcceptInvite', 'ListMyApplications'].includes(c.method));
  expect(employer.length).toBeGreaterThan(0);
  for (const c of employer) expect(c, c.method).toMatchObject({ workspace: 'ws_1' });
});

test('switching workspace reloads the pages for that company', async ({ browser, baseURL }) => {
  const backend = hireBackend({
    workspaces: [
      { id: 'ws_1', name: 'Acme Ltd', members: [{ profile_id: 'prof_e2e_recruiter', role: 'owner' }] },
      { id: 'ws_2', name: 'Beta Co', members: [{ profile_id: 'prof_e2e_recruiter', role: 'interviewer' }] },
    ],
  });
  const page = await open(browser, baseURL, backend, 'prof_e2e_recruiter');
  await page.goto('/ats/settings/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Invite a teammate' })).toBeVisible();

  await page.getByLabel('Company workspace').selectOption('ws_2');
  // Not an owner there: the team is shown, not managed.
  await expect(page.getByRole('list', { name: 'Members' })).toContainText('Interviewer');
  await expect(page.getByRole('heading', { name: 'Invite a teammate' })).toHaveCount(0);
  expect(backend.calls.filter((c) => c.method === 'ListMembers').pop()).toMatchObject({ workspace: 'ws_2' });

  // The choice survives a reload.
  await page.reload();
  await expect(page.getByLabel('Company workspace')).toHaveValue('ws_2');
});

async function blockingViolations(page: Page) {
  const r = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
    .analyze();
  return r.violations
    .filter((v) => v.impact === 'serious' || v.impact === 'critical')
    .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')}`));
}

for (const scheme of ['light', 'dark'] as const) {
  test(`workspace screens, ${scheme}: no serious or critical violations`, async ({ browser, baseURL }) => {
    const backend = hireBackend({ workspaces: [] });
    const page = await open(browser, baseURL, backend, 'prof_new');
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto('/ats/');
    await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
    await expect(page.getByRole('heading', { name: 'Create your company workspace' })).toBeVisible();
    expect(await blockingViolations(page)).toEqual([]);

    await page.getByLabel('Company name').fill('Axe Co');
    await page.getByRole('button', { name: 'Create workspace' }).click();
    await page.goto('/ats/settings/');
    await page.getByLabel('Email', { exact: true }).fill('a@example.com');
    await page.getByRole('button', { name: 'Send invite' }).click();
    await expect(page.getByRole('list', { name: 'Invites' })).toBeVisible();
    expect(await blockingViolations(page)).toEqual([]);

    await page.goto('/ats/invite?token=nope');
    await expect(page.getByRole('heading', { name: /Join your team/ })).toBeVisible();
    expect(await blockingViolations(page)).toEqual([]);
  });
}

test('creating a workspace asks for a verified email first', async ({ browser, baseURL }) => {
  const backend = hireBackend({ workspaces: [], unverified: ['prof_unverified'] });
  const page = await open(browser, baseURL, backend, 'prof_unverified');
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await page.getByLabel('Company name').fill('Shell Co');
  await page.getByRole('button', { name: 'Create workspace' }).click();
  await expect(page.getByRole('alert')).toHaveText('Verify your email address in your Stawi CV account first, then try again.');
  expect(backend.workspaces).toHaveLength(0);
});

test('the invite page sends no Referer', async ({ request }) => {
  const res = await request.get('/ats/invite?token=abc');
  expect(res.headers()['referrer-policy']).toBe('no-referrer');
});

test('an invite opened by someone signed in with another email says which email to use', async ({ browser, baseURL }) => {
  const backend = hireBackend({ emailOf: { prof_wrong: 'wrong@example.com' } });
  backend.invites.push({ id: 'inv_x', workspace_id: 'ws_1', email: 'right@example.com', role: 'recruiter', status: 'pending', token: 'tok_x' });
  const page = await open(browser, baseURL, backend, 'prof_wrong');
  await page.goto('/ats/invite?token=tok_x');
  await page.getByRole('button', { name: 'Sign in to accept the invite' }).click();
  await page.getByRole('button', { name: 'Accept invitation' }).click();
  await expect(page.getByRole('alert')).toContainText('Sign in with the email the invite was sent to');
  await expect(page.getByRole('alert')).not.toContainText('right@example.com');
});
