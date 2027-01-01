import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { hireBackend } from '../support/hire';

// Hire (the employer ATS at /ats/): signed-out landing, sign-in through the
// real auth runtime against a stub IdP, then the core employer flows against
// a stateful ATS stub.

const SEED = {
  jobs: [
    { id: 'job_1', title: 'Accounts Assistant', description: 'Keep the books.', location: 'Nairobi', status: 'open', visibility: 'published', opportunity_id: 'job_1', employer_name: 'Nakuru Dairy Co-op' },
  ],
  apps: [
    { id: 'app_1', job_id: 'job_1', profile_id: 'prof_amina_odhiambo', stage: 'screen', source: 'stawi_match', status: 'active', summary: 'Five years in bookkeeping.' },
    { id: 'app_2', job_id: 'job_1', profile_id: 'prof_brian_kiptoo', stage: 'applied', source: 'apply_form', status: 'active', cover_note: 'I kept the books for a savings group.', consent_at: '2026-11-28T09:00:00Z' },
  ],
};

async function signIn(page: Page, seed: Parameters<typeof hireBackend>[0] = SEED) {
  await mockBackends(page);
  await mockIdp(page);
  const backend = hireBackend(structuredClone(seed));
  await backend.install(page);
  await page.goto('/ats/');
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
  await expect(page.getByRole('heading', { name: 'Today', level: 1 })).toBeVisible();
  await expect(page).toHaveURL(/\/ats\/$/);
  return backend;
}

test.describe('Hire signed out', () => {
  test('the app bundle is served as JavaScript, not the HTML shell', async ({ request }) => {
    const html = await (await request.get('/ats/')).text();
    const src = html.match(/src="(\/ats\/assets\/[^"]+\.js)"/)?.[1];
    expect(src).toBeTruthy();
    const res = await request.get(src!);
    expect(res.status()).toBe(200);
    expect(res.headers()['content-type']).toContain('javascript');
    // Same for the stylesheet: the /ats/* SPA rewrite must not swallow assets.
    const css = html.match(/href="(\/ats\/assets\/[^"]+\.css)"/)?.[1];
    expect(css).toBeTruthy();
    const cssRes = await request.get(css!);
    expect(cssRes.status()).toBe(200);
    expect(cssRes.headers()['content-type']).toContain('text/css');
  });

  test('landing explains Hire and Sign in starts OIDC with the Hire callback', async ({ page }) => {
    await mockBackends(page);
    await page.goto('/ats/');
    await expect(page.getByRole('heading', { level: 1 })).toContainText('already looking');
    await expect(page.getByRole('link', { name: 'I am looking for a job' })).toHaveCount(0);
    // Employer navigation never sends them into the applicant product.
    await expect(page.getByRole('link', { name: /Stawi CV|job search|My shortlist|Saved/ })).toHaveCount(0);
    // No developer copy reaches employers.
    await expect(page.locator('body')).not.toContainText(/OIDC|VITE_|Auth mode/);

    const auth = page.waitForRequest((r) => r.url().startsWith('https://oauth2.stawi.org/oauth2/auth'));
    await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
    const url = new URL((await auth).url());
    expect(url.searchParams.get('redirect_uri')).toMatch(/\/ats\/auth\/callback\/$/);
    expect(url.searchParams.get('code_challenge_method')).toBe('S256');
  });
});

test.describe('Hire signed in', () => {
  test('post a job: it appears in the list, then open its pipeline', async ({ page }) => {
    const backend = await signIn(page);
    await expect(page.getByRole('link', { name: /Stawi CV|job search|My shortlist|Saved/ })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Settings' })).toHaveAttribute('href', '/ats/settings/');
    await page.goto('/ats/jobs/');
    await page.getByRole('button', { name: 'Post a job' }).click();
    const dialog = page.getByRole('dialog', { name: 'Post a job' });
    await expect(dialog.getByLabel('Job title')).toBeFocused();

    // Empty title is refused in place, nothing is sent.
    await dialog.getByRole('button', { name: 'Post job' }).click();
    await expect(dialog.getByRole('alert')).toHaveText('Give the job a title.');
    expect(backend.calls.filter((c) => c.method === 'CreateJob')).toHaveLength(0);

    await dialog.getByLabel('Job title').fill('Field Sales Officer');
    // The company comes from the workspace's company profile, never typed per job.
    await expect(dialog.getByLabel('Company name')).toHaveCount(0);
    await expect(dialog).toContainText('Hiring as Acme Ltd');
    await dialog.getByLabel('Where').fill('Kisumu');
    await dialog.getByRole('button', { name: 'Post job' }).click();
    await expect(dialog).toBeHidden();

    const jobs = page.getByRole('list', { name: 'Your jobs' });
    const row = jobs.getByRole('listitem').filter({ hasText: 'Field Sales Officer' });
    await expect(row).toContainText('Kisumu');
    await expect(row).toContainText('Not listed yet');
    expect(backend.calls.find((c) => c.method === 'CreateJob')?.body).toMatchObject({
      title: 'Field Sales Officer',
      location: 'Kisumu',
      employer_name: '',
    });

    await row.getByRole('button', { name: 'Candidates' }).click();
    await expect(page).toHaveURL(/\/ats\/pipeline\/\?job=job_100$/);
    await expect(page.getByRole('heading', { name: 'Field Sales Officer', level: 2 })).toBeVisible();
    await expect(page.getByText('No candidates yet')).toBeVisible();
  });

  test('reject asks first; Cancel leaves the candidate untouched, Reject rejects', async ({ page }) => {
    const backend = await signIn(page);
    await page.goto('/ats/pipeline/?job=job_1');
    const card = page.getByTestId('candidate').filter({ hasText: 'Amina Odhiambo' });
    await expect(card).toContainText('Screen');

    await card.getByRole('button', { name: 'Reject' }).click();
    const confirm = page.getByRole('dialog', { name: 'Reject Amina Odhiambo?' });
    await expect(confirm.getByRole('button', { name: 'Cancel' })).toBeFocused();
    await confirm.getByRole('button', { name: 'Cancel' }).click();
    await expect(confirm).toBeHidden();
    await expect(card).toContainText('Screen');
    expect(backend.calls.filter((c) => c.method === 'AdvanceApplication')).toHaveLength(0);
    // Focus returns to the button that opened the dialog.
    await expect(card.getByRole('button', { name: 'Reject' })).toBeFocused();

    // Escape also cancels.
    await card.getByRole('button', { name: 'Reject' }).click();
    await page.keyboard.press('Escape');
    await expect(confirm).toBeHidden();
    expect(backend.calls.filter((c) => c.method === 'AdvanceApplication')).toHaveLength(0);

    await card.getByRole('button', { name: 'Reject' }).click();
    await confirm.getByRole('button', { name: 'Reject' }).click();
    await expect(card).toContainText('Rejected');
    expect(backend.calls.find((c) => c.method === 'AdvanceApplication')?.body).toEqual({
      id: 'app_1',
      to_stage: 'rejected',
    });
  });

  test('hire asks for confirmation before marking hired', async ({ page }) => {
    const seed = structuredClone(SEED);
    seed.apps[0]!.stage = 'offer';
    const backend = await signIn(page, seed);
    await page.goto('/ats/pipeline/?job=job_1');
    const card = page.getByTestId('candidate').filter({ hasText: 'Amina Odhiambo' });
    await card.getByRole('button', { name: 'Hire' }).click();
    const confirm = page.getByRole('dialog', { name: 'Hire Amina Odhiambo?' });
    await confirm.getByRole('button', { name: 'Cancel' }).click();
    expect(backend.calls.filter((c) => c.method === 'HireApplication')).toHaveLength(0);
    await card.getByRole('button', { name: 'Hire' }).click();
    await confirm.getByRole('button', { name: 'Hire' }).click();
    await expect(card).toContainText('Hired');
  });

  test('the section and selected job survive a reload', async ({ page }) => {
    await signIn(page);
    await page.getByRole('navigation', { name: 'Hire' }).filter({ visible: true }).getByRole('link', { name: 'Pipeline' }).click();
    await expect(page).toHaveURL(/\/ats\/pipeline\/\?job=job_1$/);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Pipeline', level: 1 })).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Accounts Assistant', level: 2 })).toBeVisible();
    await expect(
      page.getByRole('navigation', { name: 'Hire' }).filter({ visible: true }).getByRole('link', { name: 'Pipeline' })
    ).toHaveAttribute('aria-current', 'page');
  });

  test('phone: every section fits one row of the bottom bar', async ({ page, viewport }) => {
    test.skip((viewport?.width ?? 0) >= 1024, 'phone only');
    await signIn(page);
    const bar = page.getByRole('navigation', { name: 'Hire' }).filter({ visible: true });
    const tops = await bar.getByRole('link').evaluateAll((as) => as.map((a) => Math.round(a.getBoundingClientRect().top)));
    // Today, Jobs, Pipeline, Settings (My interviews is hidden for now).
    expect(tops).toHaveLength(4);
    expect(new Set(tops).size).toBe(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  });
});

async function blockingViolations(page: Page) {
  const r = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
    .analyze();
  return r.violations
    .filter((v) => v.impact === 'serious' || v.impact === 'critical')
    .flatMap((v) => v.nodes.map((n) => `${v.id}: ${n.target.join(' ')} ${n.failureSummary?.split('\n')[1] ?? ''}`));
}

for (const scheme of ['light', 'dark'] as const) {
  test.describe(`Hire accessibility, ${scheme}`, () => {
    test.use({ colorScheme: scheme });

    test('landing: no serious or critical violations', async ({ page }) => {
      await mockBackends(page);
      await page.goto('/ats/');
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
      expect(await blockingViolations(page)).toEqual([]);
    });

    for (const [name, path] of [
      ['today', '/ats/'],
      ['jobs', '/ats/jobs/'],
      ['pipeline', '/ats/pipeline/?job=job_1'],
      ['settings', '/ats/settings/'],
    ] as const) {
      test(`${name}: no serious or critical violations`, async ({ page }) => {
        await signIn(page);
        await page.goto(path);
        await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
        await page.waitForLoadState('networkidle');
        expect(await blockingViolations(page)).toEqual([]);
      });
    }

    test('reject dialog open: no serious or critical violations', async ({ page }) => {
      await signIn(page);
      await page.goto('/ats/pipeline/?job=job_1');
      await page.getByTestId('candidate').first().getByRole('button', { name: 'Reject' }).click();
      await expect(page.getByRole('dialog')).toBeVisible();
      expect(await blockingViolations(page)).toEqual([]);
    });
  });
}

test('an applicant from the job board shows their cover note and when they shared their profile', async ({ page }) => {
  await signIn(page);
  await page.goto('/ats/pipeline/?job=job_1');
  const brian = page.getByTestId('candidate').filter({ hasText: 'Brian Kiptoo' });
  await expect(brian).toContainText('Applied on the job board');
  await expect(brian.getByTestId('cover-note')).toHaveText('I kept the books for a savings group.');
  await expect(brian).toContainText('Shared their profile with you on');
});

test.describe('Hire: candidate side', () => {
  // A candidate has no company workspace: "My interviews" is their own page
  // (the interview email links to it), on the candidate interview calls.
  const candidate = {
    workspaces: [],
    myApps: [{ id: 'app_9', job_id: 'job_x', job_title: 'Data Analyst', profile_id: 'me', stage: 'interview', source: 'apply_form', status: 'active' }],
    interviews: { app_9: [{ id: 'iv_1', status: 'proposed' }] },
  };

  async function openAsCandidate(page: Page, slots: Record<string, { start: string; end: string }[]>, failMyInterviews = false) {
    await mockBackends(page);
    await mockIdp(page);
    const backend = hireBackend(structuredClone({ ...candidate, slots, failMyInterviews }));
    await backend.install(page);
    await page.goto('/ats/interviews/');
    await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
    await expect(page.getByRole('heading', { name: 'My interviews', level: 1 })).toBeVisible();
    return backend;
  }

  test('with no open times, a candidate is told to wait, not to set employer hours', async ({ page }) => {
    await openAsCandidate(page, { iv_1: [] });
    await page.getByRole('button', { name: 'Choose an interview time' }).click();
    const dialog = page.getByRole('dialog');
    await expect(dialog).toContainText('No times open yet');
    await expect(dialog.getByRole('button', { name: 'Set your hours' })).toHaveCount(0);
  });

  test('a candidate books a time on their own application, without a workspace', async ({ page }) => {
    const start = '2026-12-02T09:00:00Z';
    const backend = await openAsCandidate(page, { iv_1: [{ start, end: '2026-12-02T09:30:00Z' }] });
    await page.getByRole('button', { name: 'Choose an interview time' }).click();
    await page.getByRole('dialog').getByRole('list').getByRole('button').first().click();
    await expect(page.getByText('You are booked.')).toBeVisible();
    const book = backend.calls.find((c) => c.method === 'BookMyInterview');
    expect(book).toMatchObject({ body: { application_id: 'app_9', interview_id: 'iv_1', start }, workspace: '' });
    expect(backend.calls.filter((c) => ['ListInterviews', 'ListInterviewSlots', 'BookInterview'].includes(c.method))).toEqual([]);
    // No company workspace was asked for.
    await expect(page.getByRole('heading', { name: 'Create your company workspace' })).toHaveCount(0);
  });

  test('when the interviews cannot be loaded, the candidate sees an error with a retry, not "none"', async ({ page }) => {
    await openAsCandidate(page, {}, true);
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(page.getByRole('button', { name: /try again|retry/i })).toBeVisible();
    await expect(page.getByText('No interview requested yet.')).toHaveCount(0);
  });
});
