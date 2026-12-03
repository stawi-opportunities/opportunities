import { expect, test, type Page } from '@playwright/test';
import { mockBackends } from '../support/mock';
import { mockIdp } from '../support/idp';
import { hireBackend } from '../support/hire';

// A poster's personal Hire workspace (free job posts): the "new applicant"
// message links to /ats/pipeline/?job=<post>&workspace=<personal>. Hire
// opens that workspace, shows it as "My job posts", and keeps the hiring
// steps (shortlist, reject, interviews) while the post itself is managed
// on the Post a job page (the ATS refuses CreateJob/CloseJob/PublishJob there).

test.use({ viewport: { width: 360, height: 740 } });

const ME = 'prof_e2e_recruiter';
const POST_JOB = 'job_post_1';

function backend() {
  return hireBackend({
    workspaces: [
      { id: 'ws_1', name: 'Acme Ltd', members: [{ profile_id: ME, role: 'owner' }] },
      { id: 'ws_me', name: 'My job posts', kind: 'personal', members: [{ profile_id: ME, role: 'owner' }] },
      { id: 'ws_other', name: 'Someone else', kind: 'personal', members: [{ profile_id: 'prof_other', role: 'owner' }] },
    ],
    jobs: [
      { id: 'job_acme', title: 'Accounts assistant', description: 'Books', location: 'Nairobi', status: 'open', visibility: 'published', workspace_id: 'ws_1' },
      { id: POST_JOB, title: 'House help', description: 'Cooking and cleaning, Monday to Saturday.', location: 'Nakuru', status: 'open', visibility: 'published', workspace_id: 'ws_me' },
    ],
    apps: [
      { id: 'app_1', job_id: POST_JOB, profile_id: 'prof_jane_doe', stage: 'applied', source: 'apply_form', status: 'active', cover_note: 'I can start on Monday.', consent_at: '2026-12-03T08:00:00Z' },
      { id: 'app_2', job_id: POST_JOB, profile_id: 'prof_amina_k', stage: 'applied', source: 'apply_form', status: 'active' },
    ],
  });
}

async function signedIn(page: Page, b: ReturnType<typeof hireBackend>, path: string) {
  await mockBackends(page);
  await mockIdp(page, { sub: ME });
  await b.install(page);
  await page.goto(path);
  await page.getByRole('button', { name: 'Sign in to start hiring' }).click();
}

test('the applicant link opens the personal workspace on the post, with hiring steps but no job edits', async ({ page }) => {
  const b = backend();
  await signedIn(page, b, `/ats/pipeline/?job=${POST_JOB}&workspace=ws_me`);

  await expect(page.getByRole('heading', { name: 'Pipeline', level: 1 })).toBeVisible();
  // The linked workspace is selected (not the first one), shown as "My job posts".
  await expect(page.getByLabel('Company workspace')).toHaveValue('ws_me');
  await expect(page.getByLabel('Company workspace').locator('option:checked')).toHaveText('My job posts');
  await expect(page.getByLabel('Company workspace').locator('optgroup[label="Job posts"] option')).toHaveText(['My job posts']);
  const note = page.getByTestId('posts-workspace');
  await expect(note.getByRole('heading', { name: 'My job posts' })).toBeVisible();
  await expect(note).toContainText('Applicants to your free job posts');
  // Every employer call acted in the personal workspace.
  expect(b.calls.find((c) => c.method === 'ListApplications')).toMatchObject({ body: { job_id: POST_JOB }, workspace: 'ws_me' });
  // The parameter is consumed, so a later switch is not undone by a reload.
  await expect(page).toHaveURL(new RegExp(`/ats/pipeline/\\?job=${POST_JOB}$`));

  // The post's pipeline with its applicants.
  await expect(page.getByRole('heading', { name: 'House help', level: 2 })).toBeVisible();
  await expect(page.getByTestId('candidate')).toHaveCount(2);
  await expect(page.getByTestId('cover-note')).toHaveText('I can start on Monday.');

  // Managed elsewhere: a full-page link, and no create/edit/close/publish here.
  await expect(page.getByRole('link', { name: 'Manage this post' })).toHaveAttribute('href', '/post-job/#mine');
  await expect(page.getByRole('button', { name: /Post a job|Close job|List on|Unlist|Edit/ })).toHaveCount(0);

  // Shortlist (advance) and reject still work.
  const jane = page.getByTestId('candidate').first();
  await jane.getByRole('button', { name: 'Move to Screen' }).click();
  await expect(page.getByText(/moved to Screen/)).toBeVisible();
  expect(b.calls.filter((c) => c.method === 'AdvanceApplication').pop()).toMatchObject({ body: { id: 'app_1', to_stage: 'screen' }, workspace: 'ws_me' });
  await expect(page.getByTestId('candidate').nth(1).getByRole('button', { name: 'Schedule interview' })).toBeVisible();
  await page.getByTestId('candidate').nth(1).getByRole('button', { name: 'Reject' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Reject' }).click();
  await expect(page.getByText(/rejected\./)).toBeVisible();
  expect(b.calls.filter((c) => c.method === 'AdvanceApplication').pop()).toMatchObject({ body: { id: 'app_2', to_stage: 'rejected' } });

  // Jobs: the post is listed with "Manage this post" and no job actions.
  await page.goto('/ats/jobs/');
  await expect(page.getByRole('heading', { name: 'Jobs', level: 1 })).toBeVisible();
  const jobs = page.getByRole('list', { name: 'Your jobs' });
  await expect(jobs.getByRole('listitem')).toHaveCount(1);
  await expect(jobs).toContainText('House help');
  await expect(jobs.getByRole('link', { name: 'Manage this post' })).toHaveAttribute('href', '/post-job/#mine');
  await expect(page.getByRole('button', { name: /Post a job|Close job|List on|Unlist/ })).toHaveCount(0);
  expect(b.calls.filter((c) => ['CreateJob', 'CloseJob', 'PublishJob', 'UnpublishJob', 'UpdateJob'].includes(c.method))).toHaveLength(0);

  // Switching to the company workspace brings the job actions back.
  await page.getByLabel('Company workspace').selectOption('ws_1');
  await expect(page.getByRole('button', { name: 'Post a job' })).toBeVisible();
  await expect(page.getByTestId('posts-workspace')).toHaveCount(0);
  await expect(page.getByRole('list', { name: 'Your jobs' })).toContainText('Accounts assistant');
});

test('a workspace the person is not a member of is ignored', async ({ page }) => {
  const b = backend();
  await signedIn(page, b, '/ats/pipeline/?workspace=ws_other');

  await expect(page.getByRole('heading', { name: 'Pipeline', level: 1 })).toBeVisible();
  // Falls back to the usual choice (the first workspace) and never asks the other one.
  await expect(page.getByLabel('Company workspace')).toHaveValue('ws_1');
  await expect(page.getByTestId('posts-workspace')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Accounts assistant', level: 2 })).toBeVisible();
  expect(b.calls.filter((c) => c.workspace === 'ws_other')).toHaveLength(0);
});
