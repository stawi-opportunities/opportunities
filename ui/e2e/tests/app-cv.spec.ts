import { expect as baseExpect, test } from '@playwright/test';
import { candidateState, signIn } from '../support/session';

// Async CV sectioning (PR 260): the upload answers "processing", the CV tab
// polls GET /me/cv with a calm status and no error toast, then shows what
// was filled. Upload errors (413 too large, 429 rate limited) read plainly.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const cvFile = { name: 'amina-cv.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4 fixture') };

test('upload, then "Reading your CV…" while it is processed, then the filled fields', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', cvAsync: { readyAfterMs: 6000, outcome: 'done' } });
  await signIn(page, state, '/dashboard/#cv');
  await page.locator('#cv-upload input[type=file]').setInputFiles(cvFile);
  const status = page.getByTestId('cv-reading');
  await expect(status).toContainText('Reading your CV');
  // While processing: no error, and no second upload.
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect(page.locator('#cv-upload').getByRole('button', { name: /Replace CV|Upload CV/ })).toBeDisabled();
  await expect(status).toHaveCount(0);
  await expect(page.getByText('Your CV is read. We filled 2 empty fields.')).toBeVisible();
  await expect(page.getByText(/Auto-filled from last upload/)).toContainText('about, skills');
  await expect(page.getByText('Triage')).toBeVisible();
});

test('edits made while the CV is read are never overwritten', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', cvAsync: { readyAfterMs: 6000, outcome: 'done', gap: true } });
  await signIn(page, state, '/dashboard/#cv');
  await page.locator('#cv-upload input[type=file]').setInputFiles(cvFile);
  await expect(page.getByTestId('cv-reading')).toContainText('Reading your CV');
  const about = page.getByLabel('About you');
  await about.fill('My own words, not saved yet.');
  // Done: the edit stays and the filled fields wait for an explicit choice.
  // (The gap answers without structure_status in between did not count as a failure.)
  const pending = page.getByTestId('cv-pending-fill');
  await expect(pending).toBeVisible();
  await expect(about).toHaveValue('My own words, not saved yet.');
  await expect(page.getByTestId('cv-reading')).toHaveCount(0);
  await pending.getByRole('button', { name: 'Load the filled fields' }).click();
  await expect(about).toHaveValue('Nurse with eight years on surgical wards.');
});

test('sectioning that fails says so calmly; the file is kept', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', cvAsync: { readyAfterMs: 3000, outcome: 'failed' } });
  await signIn(page, state, '/dashboard/#cv');
  await page.locator('#cv-upload input[type=file]').setInputFiles(cvFile);
  await expect(page.getByTestId('cv-reading')).toContainText('could not read the sections');
  await expect(page.getByTestId('cv-reading')).toContainText('Your file is saved');
});

test('coming back while a CV is still being read resumes the status', async ({ page }) => {
  const state = candidateState({ subscription: 'active', plan: 'starter', cvAsync: { readyAfterMs: 6000, outcome: 'done' } });
  await signIn(page, state, '/dashboard/#cv');
  await expect(page.getByTestId('cv-reading')).toContainText('Reading your CV');
  await expect(page.getByText('Your CV is read. We filled 2 empty fields.')).toBeVisible();
});

for (const c of [
  { status: 413, body: { title: 'document_too_large', code: 'document_too_large' }, text: /too large/ },
  { status: 429, body: { title: 'rate_limited', detail: 'too many uploads', retry_after_seconds: 120 }, text: /Try again in about 2 minutes/ },
  { status: 503, body: { title: 'enqueue_failed', code: 'enqueue_failed' }, text: /could not start reading/ },
  { status: 422, body: { title: 'unsupported_document' }, text: /Save it as PDF or \.docx and try again/ },
]) {
  test(`upload answered ${c.status} reads plainly`, async ({ page }) => {
    const state = candidateState({
      subscription: 'active',
      plan: 'starter',
      cvUploadError: { status: c.status, body: c.body },
    });
    await signIn(page, state, '/dashboard/#cv');
    await page.locator('#cv-upload input[type=file]').setInputFiles(cvFile);
    await expect(page.getByText(c.text)).toBeVisible();
    // The upload panel and the toasts never show the raw transport error.
    await expect(page.getByRole('main').getByText(/API \d{3}/)).toHaveCount(0);
    await expect(page.getByRole('alert').filter({ hasText: /API \d{3}/ })).toHaveCount(0);
  });
}
