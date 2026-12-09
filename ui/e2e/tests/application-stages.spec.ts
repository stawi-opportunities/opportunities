import { expect as baseExpect, test, type Page } from '@playwright/test';
import { candidateState, makeMatches, signIn, type CandidateState } from '../support/session';
// @ts-ignore -- plain ESM fixture module
import { NOW } from '../fixtures/data.mjs';

// Applications tab: the seeker moves an application on (applied → interview
// …) and says how they applied (online, by phone, in person). Both are saved
// to the account (PUT /me/applications/{id}/stage), not this browser, and
// stages older versions kept in localStorage move up once.
const expect = baseExpect.configure({ timeout: 20_000 });
test.describe.configure({ timeout: 60_000 });

const LOCAL_KEY = 'stawi.application.stage.overrides.v1';
const iso = (ms: number) => new Date(ms).toISOString();

function appliedRows(): unknown[] {
  const titles = ['House help, Kilimani', 'Night watchman', 'Registered nurse'];
  return makeMatches(3).map((m, i) => ({
    ...(m as object),
    title: titles[i],
    application: {
      status: 'submitted',
      applied_at: iso(NOW - (i + 1) * 86_400_000),
      last_event_at: iso(NOW - (i + 1) * 86_400_000),
      method: 'manual',
      ...(i === 2 ? { stage: 'interview', channel: 'online' } : {}),
    },
  }));
}

function stateWithApplications(over: Partial<CandidateState> = {}): CandidateState {
  return candidateState({
    subscription: 'active',
    plan: 'starter',
    applied: appliedRows(),
    ...over,
  });
}

async function openApplications(page: Page, state: CandidateState) {
  await signIn(page, state, '/dashboard/#applications');
  await expect(page.getByRole('heading', { name: 'Application pipeline' })).toBeVisible();
}

function stageOf(state: CandidateState, id: string) {
  const row = (state.applied ?? []).find(
    (r) => (r as { opportunity_id: string }).opportunity_id === id
  ) as {
    application: { stage?: string; channel?: string };
  };
  return row.application;
}

test.beforeEach(async ({ page }) => {
  await page.clock.setFixedTime(new Date(NOW));
});

test('a stage change is saved on the server, not this browser', async ({ page }) => {
  const state0 = stateWithApplications();
  await openApplications(page, state0);

  const applied = page.getByTestId('stage-column-applied');
  const interview = page.getByTestId('stage-column-interview');
  await expect(applied.getByTestId('application-item')).toHaveCount(2);
  await expect(interview.getByTestId('application-item')).toHaveCount(1);

  const select = page.getByRole('combobox', {
    name: 'Where it stands: Night watchman',
  });
  const box = await select.boundingBox();
  expect(box?.height ?? 0).toBeGreaterThanOrEqual(44);
  await select.focus();
  await select.selectOption({ label: 'Interview' });

  await expect(page.getByRole('status').filter({ hasText: 'Moved to Interview.' })).toBeVisible();
  await expect(interview.getByTestId('application-item')).toHaveCount(2);
  await expect(applied.getByTestId('application-item')).toHaveCount(1);
  // The card moved columns; keyboard focus stays on its stage control.
  await expect(
    page.getByRole('combobox', { name: 'Where it stands: Night watchman' })
  ).toBeFocused();
  expect(state0.posts['/me/applications/opp-1/stage']?.at(-1)).toEqual({
    stage: 'interview',
  });
  expect(stageOf(state0, 'opp-1').stage).toBe('interview');
  // Nothing is kept in this browser any more.
  expect(await page.evaluate((k) => localStorage.getItem(k), LOCAL_KEY)).toBeNull();

  // Another device (a fresh load) sees the same stage.
  await page.reload();
  await expect(page.getByRole('combobox', { name: 'Where it stands: Night watchman' })).toHaveValue(
    'interview'
  );
});

test('says how they applied: in person', async ({ page }) => {
  const state0 = stateWithApplications();
  await openApplications(page, state0);
  const how = page.getByRole('combobox', {
    name: 'How you applied: House help, Kilimani',
  });
  await expect(how).toHaveValue('');
  expect((await how.boundingBox())?.height ?? 0).toBeGreaterThanOrEqual(44);
  await how.selectOption({ label: 'In person' });
  await expect(
    page.getByRole('status').filter({ hasText: 'Saved how you applied.' })
  ).toBeVisible();
  expect(state0.posts['/me/applications/opp-0/stage']?.at(-1)).toEqual({
    channel: 'in_person',
  });
  expect(stageOf(state0, 'opp-0').channel).toBe('in_person');
});

test('a failed save puts the card back and says so', async ({ page }) => {
  const state0 = stateWithApplications({ stageError: 503 });
  await openApplications(page, state0);
  const select = page.getByRole('combobox', { name: 'Where it stands: Night watchman' });
  await select.focus();
  await select.selectOption({ label: 'Offer' });
  await expect(page.getByRole('alert').filter({ hasText: 'Could not save that.' })).toBeVisible();
  await expect(page.getByRole('combobox', { name: 'Where it stands: Night watchman' })).toHaveValue(
    'applied'
  );
  await expect(page.getByTestId('stage-column-offer').getByTestId('application-item')).toHaveCount(
    0
  );
  // The card moved back; focus stays on its stage control.
  await expect(select).toBeFocused();
});

test('stages kept in this browser by older versions move to the server once, then are cleared', async ({
  page,
}) => {
  const state0 = stateWithApplications();
  // An older version left stages here: one the server lacks, one it has newer.
  await page.addInitScript(
    ([k]) => {
      if (sessionStorage.getItem('seeded')) return;
      sessionStorage.setItem('seeded', '1');
      localStorage.setItem(k, JSON.stringify({ 'opp-0': 'offer', 'opp-2': 'rejected' }));
    },
    [LOCAL_KEY]
  );
  await openApplications(page, state0);

  expect(state0.posts['/me/applications/opp-0/stage']).toEqual([
    { stage: 'offer', if_unset: true },
  ]);
  expect(state0.posts['/me/applications/opp-2/stage']).toEqual([
    { stage: 'rejected', if_unset: true },
  ]);
  // The server's own (newer) stage wins; the unset one took the local stage.
  await expect(
    page.getByRole('combobox', {
      name: 'Where it stands: House help, Kilimani',
    })
  ).toHaveValue('offer');
  await expect(
    page.getByRole('combobox', { name: 'Where it stands: Registered nurse' })
  ).toHaveValue('interview');
  expect(await page.evaluate((k) => localStorage.getItem(k), LOCAL_KEY)).toBeNull();

  // Next load pushes nothing again.
  await page.reload();
  await expect(page.getByRole('heading', { name: 'Application pipeline' })).toBeVisible();
  expect(state0.posts['/me/applications/opp-0/stage']).toHaveLength(1);
});

test('when the server cannot take the old stages, they stay in this browser for next time', async ({
  page,
}) => {
  const state0 = stateWithApplications({ stageError: 503 });
  await page.addInitScript(
    ([k]) => {
      if (sessionStorage.getItem('seeded')) return;
      sessionStorage.setItem('seeded', '1');
      localStorage.setItem(k, JSON.stringify({ 'opp-0': 'offer' }));
    },
    [LOCAL_KEY]
  );
  await openApplications(page, state0);
  await expect(page.getByTestId('application-item')).toHaveCount(3);
  expect(state0.posts['/me/applications/opp-0/stage']).toHaveLength(1);
  expect(
    JSON.parse((await page.evaluate((k) => localStorage.getItem(k), LOCAL_KEY)) ?? '{}')
  ).toEqual({
    'opp-0': 'offer',
  });
});

// Screenshots for the PR: SHOTS_DIR=… npx playwright test application-stages
for (const scheme of ['light', 'dark'] as const) {
  test.describe(`screenshots (${scheme})`, () => {
    test.use({ colorScheme: scheme });
    test('applications tab', async ({ page }, info) => {
      const dir = process.env.SHOTS_DIR;
      test.skip(!dir, 'set SHOTS_DIR to write screenshots');
      const state0 = stateWithApplications();
      await openApplications(page, state0);
      await expect(page.getByTestId('application-item')).toHaveCount(3);
      await page
        .getByRole('combobox', { name: 'How you applied: Night watchman' })
        .selectOption({ label: 'By phone' });
      await page.waitForTimeout(4000); // let the toast go
      const width = info.project.name === 'mobile' ? 390 : 1440;
      await page.screenshot({
        path: `${dir}/applications-${width}-${scheme}.png`,
        fullPage: true,
      });
    });
  });
}
