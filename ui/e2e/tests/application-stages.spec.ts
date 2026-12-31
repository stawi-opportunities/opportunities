import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, signIn, type CandidateState } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// Unified Stawi CV tracker: Stawi Hire and External applications in one list.
// Stage corrections, external confirmation and manual external adds are saved
// to the account through the tracker API.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const iso = (ms: number) => new Date(ms).toISOString();

function trackerRows() {
  return [
    {
      application_id: 'hire-1',
      opportunity_id: 'stawi_hire:job-1',
      source: 'stawi_hire',
      source_label: 'Stawi Hire',
      source_ref: 'hire_app_1',
      job_title: 'Operations Supervisor',
      employer: 'Acme Logistics',
      stage: 'in_review',
      submission_confirmed: true,
      submission_state: 'confirmed',
      applied_at: iso(NOW - 3 * 86_400_000),
      opened_at: iso(NOW - 3 * 86_400_000),
      last_update_at: iso(NOW - 86_400_000),
      last_employer_event_at: iso(NOW - 86_400_000),
      provenance: 'stawi_hire_platform',
      stage_provenance: 'stawi_hire_platform',
    },
    {
      application_id: 'ext-1',
      opportunity_id: 'external:1',
      source: 'external',
      source_label: 'External',
      job_title: 'Logistics Clerk',
      employer: 'Beta Ltd',
      job_url: 'https://beta.example/jobs/7',
      job_source: 'LinkedIn',
      stage: '',
      submission_confirmed: false,
      submission_state: 'opened',
      opened_at: iso(NOW - 86_400_000),
      last_update_at: iso(NOW - 86_400_000),
      provenance: 'opened',
    },
  ];
}

function stateWithApplications(over: Partial<CandidateState> = {}): CandidateState {
  return candidateState({
    subscription: 'active',
    plan: 'starter',
    tracker: trackerRows(),
    ...over,
  });
}

async function openApplications(page: Page, state: CandidateState) {
  await signIn(page, state, '/dashboard/#applications');
  await expect(page.getByRole('heading', { name: 'Application pipeline' })).toBeVisible();
}

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

test('both sources appear in one labelled list and stage corrections are saved', async ({ page }) => {
  const state0 = stateWithApplications();
  await openApplications(page, state0);

  const items = page.getByTestId('application-item');
  await expect(items).toHaveCount(2);
  await expect(page.getByTestId('tracker-source')).toHaveText(['Stawi Hire', 'External']);
  await expect(page.getByText('Operations Supervisor')).toBeVisible();
  await expect(page.getByText('Logistics Clerk')).toBeVisible();
  await expect(items.nth(1).getByTestId('submission-state')).toHaveText(
    'Opened — not confirmed submitted'
  );
  await expect(page.getByText(/Found on LinkedIn/)).toBeVisible();

  const select = page.getByRole('combobox', { name: 'Where it stands: Operations Supervisor' });
  await select.selectOption({ label: 'Offer' });
  await expect(page.getByRole('status').filter({ hasText: 'Moved to Offer.' })).toBeVisible();
  expect(state0.posts['/me/applications/hire-1']?.at(-1)).toEqual({ stage: 'offer' });
  expect((state0.tracker ?? [])[0].stage).toBe('offer');
});

test('a manual external application starts opened and is confirmed explicitly', async ({ page }) => {
  const state0 = stateWithApplications({ tracker: [] });
  await openApplications(page, state0);

  const form = page.getByTestId('add-external-form');
  await form.getByLabel('Job title').fill('Data Clerk');
  await form.getByLabel('Employer').fill('Gamma Co');
  await form.getByLabel('Job link').fill('https://gamma.example/1');
  await form.getByLabel('Where you found it').fill('Company site');
  await form.getByRole('button', { name: 'Add external application' }).click();

  await expect(page.getByText('Data Clerk')).toBeVisible();
  await expect(page.getByTestId('submission-state')).toHaveText(
    'Opened — not confirmed submitted'
  );
  await expect(
    page.getByRole('combobox', { name: 'Where it stands: Data Clerk' })
  ).toBeDisabled();
  expect(state0.posts['/me/applications/external']?.at(-1)).toMatchObject({
    job_title: 'Data Clerk',
    confirmed: false,
  });

  await page.getByRole('button', { name: 'I submitted this application' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Marked as submitted.' })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Where it stands: Data Clerk' })).toBeEnabled();
  await expect(
    page.getByRole('combobox', { name: 'Where it stands: Data Clerk' })
  ).toHaveValue('applied');
  expect(state0.posts['/me/applications/ext-1/confirm']).toHaveLength(1);
});

test('a failed stage save keeps the previous stage and says so', async ({ page }) => {
  const state0 = stateWithApplications({ stageError: 503 });
  await openApplications(page, state0);
  const select = page.getByRole('combobox', { name: 'Where it stands: Operations Supervisor' });
  await select.selectOption({ label: 'Offer' });
  await expect(page.getByRole('alert').filter({ hasText: 'Could not save that.' })).toBeVisible();
  await expect(select).toHaveValue('in_review');
});
