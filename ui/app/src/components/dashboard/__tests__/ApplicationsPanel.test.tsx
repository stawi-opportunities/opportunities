import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { ApplicationsPanel } from '../ApplicationsPanel';
import * as api from '@/api/applications';
import * as emailInsightsApi from '@/api/emailInsights';

vi.mock('@/api/candidates', () => ({
  setApplicationStage: vi.fn(),
}));
vi.mock('@/api/emailInsights', () => ({
  confirmSignal: vi.fn(),
  correctSignal: vi.fn(),
}));
vi.mock('@/api/applications', async (orig) => {
  const actual = await orig<typeof import('@/api/applications')>();
  return {
    ...actual,
    fetchTrackerApplications: vi.fn(),
    fetchTrackerDetail: vi.fn(),
    createExternalApplication: vi.fn(),
    confirmTrackerApplication: vi.fn(),
    patchTrackerApplication: vi.fn(),
    addTrackerNote: vi.fn(),
    deleteTrackerNote: vi.fn(),
    addTrackerReminder: vi.fn(),
    updateTrackerReminder: vi.fn(),
    deleteTrackerReminder: vi.fn(),
    fetchTrackerReminderSettings: vi.fn(),
    updateTrackerReminderSettings: vi.fn(),
    generateFollowUpDraft: vi.fn(),
    updateTrackerDraft: vi.fn(),
    createTrackerInterview: vi.fn(),
    updateTrackerInterview: vi.fn(),
    generateInterviewPrep: vi.fn(),
    updateInterviewPrep: vi.fn(),
    saveTrackerOffer: vi.fn(),
    generateOfferGuidance: vi.fn(),
    generateOfferDraft: vi.fn(),
    prepareExternalApplyPack: vi.fn(),
  };
});

const fetchApps = api.fetchTrackerApplications as ReturnType<typeof vi.fn>;
const createExternal = api.createExternalApplication as ReturnType<typeof vi.fn>;
const confirmApp = api.confirmTrackerApplication as ReturnType<typeof vi.fn>;
const patchApp = api.patchTrackerApplication as ReturnType<typeof vi.fn>;
const fetchSettings = api.fetchTrackerReminderSettings as ReturnType<typeof vi.fn>;
const patchSettings = api.updateTrackerReminderSettings as ReturnType<typeof vi.fn>;
const updateReminder = api.updateTrackerReminder as ReturnType<typeof vi.fn>;
const generateDraft = api.generateFollowUpDraft as ReturnType<typeof vi.fn>;
const updateDraft = api.updateTrackerDraft as ReturnType<typeof vi.fn>;
const createInterview = api.createTrackerInterview as ReturnType<typeof vi.fn>;
const generatePrep = api.generateInterviewPrep as ReturnType<typeof vi.fn>;
const updatePrep = api.updateInterviewPrep as ReturnType<typeof vi.fn>;
const saveOffer = api.saveTrackerOffer as ReturnType<typeof vi.fn>;
const offerGuidance = api.generateOfferGuidance as ReturnType<typeof vi.fn>;
const offerDraft = api.generateOfferDraft as ReturnType<typeof vi.fn>;
const confirmEmailSignal = emailInsightsApi.confirmSignal as ReturnType<typeof vi.fn>;
const correctEmailSignal = emailInsightsApi.correctSignal as ReturnType<typeof vi.fn>;

const base = {
  opened_at: '2026-12-01T10:00:00Z',
  last_update_at: '2026-12-02T10:00:00Z',
  submission_state: 'confirmed' as const,
  submission_confirmed: true,
  source_label: 'External',
  source: 'external' as const,
  job_title: 'Cook',
};

const hireApp: api.TrackerApplication = {
  ...base,
  application_id: 'hire_1',
  opportunity_id: 'stawi_hire:job_1',
  source: 'stawi_hire',
  source_label: 'Stawi Hire',
  source_ref: 'hire_app_1',
  job_title: 'Operations Supervisor',
  employer: 'Acme Logistics',
  stage: 'in_review',
  applied_at: '2026-12-01T10:00:00Z',
  provenance: 'stawi_hire_platform',
  last_employer_event_at: '2026-12-02T10:00:00Z',
};

const openedExternal: api.TrackerApplication = {
  ...base,
  application_id: 'ext_open',
  opportunity_id: 'external:1',
  job_title: 'Logistics Clerk',
  employer: 'Beta Ltd',
  job_url: 'https://beta.example/jobs/7',
  job_source: 'LinkedIn',
  stage: '',
  submission_state: 'opened',
  submission_confirmed: false,
  applied_at: undefined,
  provenance: 'opened',
};

beforeEach(() => {
  vi.clearAllMocks();
  fetchApps.mockResolvedValue([]);
  confirmEmailSignal.mockResolvedValue({ signal: { id: 'sig_1', status: 'confirmed' } });
  correctEmailSignal.mockResolvedValue({ signal: { id: 'sig_1', status: 'corrected' } });
  patchApp.mockImplementation(async (id: string, patch: Record<string, unknown>) => ({
    ...(id === 'ext_open' ? openedExternal : hireApp),
    ...patch,
    submission_confirmed: true,
    submission_state: 'confirmed',
    stage: (patch.stage as string) ?? 'applied',
  }));
  confirmApp.mockImplementation(async () => ({
    ...openedExternal,
    stage: 'applied',
    submission_confirmed: true,
    submission_state: 'confirmed',
    applied_at: '2026-12-30T12:00:00Z',
    provenance: 'candidate',
  }));
  (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue({
    application: hireApp,
    events: [],
    notes: [],
    reminders: [],
    interviews: [],
    drafts: [],
  });
  fetchSettings.mockResolvedValue({
    followup_opt_in: false,
    interview_opt_in: true,
    followup_delay_days: 7,
  });
  patchSettings.mockImplementation(async (patch: Record<string, unknown>) => ({
    followup_opt_in: false,
    interview_opt_in: true,
    followup_delay_days: 7,
    ...patch,
  }));
});

describe('ApplicationsPanel unified tracker', () => {
  it('shows Stawi Hire and External applications in one list with labels, dates and provenance', async () => {
    fetchApps.mockResolvedValue([hireApp, openedExternal]);
    render(<ApplicationsPanel />);

    expect(await screen.findByText('Operations Supervisor')).toBeInTheDocument();
    expect(screen.getByText('Logistics Clerk')).toBeInTheDocument();
    const items = screen.getAllByTestId('application-item');
    expect(items).toHaveLength(2);

    const hire = items.find((el) => el.dataset.source === 'stawi_hire')!;
    expect(within(hire).getByTestId('tracker-source')).toHaveTextContent('Stawi Hire');
    expect(within(hire).getByText(/Updated through Stawi Hire/)).toBeInTheDocument();
    expect(within(hire).getByLabelText('Where it stands: Operations Supervisor')).toHaveValue(
      'in_review'
    );

    const ext = items.find((el) => el.dataset.source === 'external')!;
    expect(within(ext).getByTestId('tracker-source')).toHaveTextContent('External');
    expect(within(ext).getByTestId('submission-state')).toHaveTextContent('Opened');
    expect(within(ext).getByText(/Found on LinkedIn/)).toBeInTheDocument();
    expect(within(ext).getByLabelText('Where it stands: Logistics Clerk')).toBeDisabled();
    expect(
      within(ext).getByRole('button', { name: 'I submitted this application' })
    ).toBeInTheDocument();
  });

  it('corrects a stage through the unified tracker API', async () => {
    fetchApps.mockResolvedValue([hireApp]);
    render(<ApplicationsPanel />);
    const select = await screen.findByLabelText('Where it stands: Operations Supervisor');
    fireEvent.change(select, { target: { value: 'offer' } });

    await waitFor(() => expect(patchApp).toHaveBeenCalledWith('hire_1', { stage: 'offer' }));
    await waitFor(() =>
      expect(screen.getByLabelText('Where it stands: Operations Supervisor')).toHaveValue('offer')
    );
  });

  it('adds an external application as opened and confirms it afterwards', async () => {
    fetchApps.mockResolvedValue([]);
    createExternal.mockResolvedValue(openedExternal);
    render(<ApplicationsPanel />);

    fireEvent.change(await screen.findByLabelText('Job title'), {
      target: { value: 'Logistics Clerk' },
    });
    fireEvent.change(screen.getByLabelText('Employer'), { target: { value: 'Beta Ltd' } });
    fireEvent.change(screen.getByLabelText('Job link'), {
      target: { value: 'https://beta.example/jobs/7' },
    });
    fireEvent.change(screen.getByLabelText('Where you found it'), {
      target: { value: 'LinkedIn' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Add external application' }));

    await waitFor(() =>
      expect(createExternal).toHaveBeenCalledWith({
        job_title: 'Logistics Clerk',
        employer: 'Beta Ltd',
        job_url: 'https://beta.example/jobs/7',
        job_source: 'LinkedIn',
        confirmed: false,
      })
    );

    const confirm = await screen.findByRole('button', { name: 'I submitted this application' });
    fireEvent.click(confirm);
    await waitFor(() => expect(confirmApp).toHaveBeenCalledWith('ext_open'));
    expect(screen.queryByRole('button', { name: 'I submitted this application' })).toBeNull();
    expect(screen.getByLabelText('Where it stands: Logistics Clerk')).toHaveValue('applied');
  });

  it('adds an external application directly as confirmed submitted with a stage', async () => {
    fetchApps.mockResolvedValue([]);
    createExternal.mockResolvedValue({
      ...openedExternal,
      stage: 'interview',
      submission_confirmed: true,
    });
    render(<ApplicationsPanel />);

    fireEvent.change(await screen.findByLabelText('Job title'), {
      target: { value: 'Logistics Clerk' },
    });
    fireEvent.change(screen.getByLabelText('Have you submitted it?'), {
      target: { value: 'submitted' },
    });
    fireEvent.change(screen.getByLabelText('Stage'), { target: { value: 'interview' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add external application' }));

    await waitFor(() =>
      expect(createExternal).toHaveBeenCalledWith(
        expect.objectContaining({ confirmed: true, stage: 'interview' })
      )
    );
  });

  it('opts into follow-up reminders from the tracker settings', async () => {
    fetchApps.mockResolvedValue([hireApp]);
    patchSettings.mockResolvedValue({
      followup_opt_in: true,
      interview_opt_in: true,
      followup_delay_days: 7,
      scheduled_count: 1,
    });
    render(<ApplicationsPanel />);
    const toggle = await screen.findByLabelText('Follow-up reminders for my applications');
    expect(fetchSettings).toHaveBeenCalled();
    expect(toggle).not.toBeChecked();
    fireEvent.click(toggle);
    await waitFor(() => expect(patchSettings).toHaveBeenCalledWith({ followup_opt_in: true }));
    await waitFor(() => expect(toggle).toBeChecked());
  });

  it('opts into deadline reminders for external applications from tracker settings', async () => {
    fetchApps.mockResolvedValue([openedExternal]);
    patchSettings.mockResolvedValue({
      followup_opt_in: false,
      interview_opt_in: true,
      deadline_opt_in: true,
      followup_delay_days: 7,
      scheduled_count: 1,
    });
    render(<ApplicationsPanel />);
    const toggle = await screen.findByLabelText('Deadline reminders for external applications');
    expect(toggle).not.toBeChecked();
    fireEvent.click(toggle);
    await waitFor(() => expect(patchSettings).toHaveBeenCalledWith({ deadline_opt_in: true }));
    await waitFor(() => expect(toggle).toBeChecked());
  });

  it('makes reminders actionable: snooze, already followed up, mark response, dismiss', async () => {
    fetchApps.mockResolvedValue([hireApp]);
    const reminder = {
      reminder_id: 'rem_1',
      due_at: '2026-12-10T10:00:00Z',
      status: 'pending' as const,
      kind: 'followup' as const,
      note: 'Check in',
    };
    const detail = {
      application: hireApp,
      events: [],
      notes: [],
      reminders: [reminder],
      interviews: [],
      drafts: [],
    };
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue(detail);
    updateReminder.mockResolvedValue({ ...reminder, status: 'done' });
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const snooze = await screen.findByRole('button', { name: 'Snooze 3 days' });
    fireEvent.click(snooze);
    await waitFor(() =>
      expect(updateReminder).toHaveBeenCalledWith(
        'hire_1',
        'rem_1',
        expect.objectContaining({ action: 'snooze', due_at: expect.any(String) })
      )
    );
    fireEvent.click(screen.getByRole('button', { name: 'I already followed up' }));
    await waitFor(() =>
      expect(updateReminder).toHaveBeenCalledWith('hire_1', 'rem_1', {
        action: 'already_followed_up',
      })
    );
    fireEvent.click(screen.getByRole('button', { name: 'Mark response' }));
    await waitFor(() =>
      expect(updateReminder).toHaveBeenCalledWith('hire_1', 'rem_1', {
        action: 'mark_response',
      })
    );
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
    await waitFor(() =>
      expect(updateReminder).toHaveBeenCalledWith('hire_1', 'rem_1', { action: 'dismiss' })
    );
  });

  it('drafts a grounded follow-up on request and lets the candidate edit/copy it', async () => {
    fetchApps.mockResolvedValue([hireApp]);
    const draft = {
      draft_id: 'dr_1',
      application_id: 'hire_1',
      kind: 'followup',
      subject: 'Follow-up on my Operations Supervisor application',
      body: 'Hello Acme Logistics hiring team, I am following up on my application.',
      facts: ['Role: Operations Supervisor (from your application record)'],
      missing: ['Employer name is not recorded'],
      created_at: '2026-12-31T10:00:00Z',
      updated_at: '2026-12-31T10:00:00Z',
    };
    const baseDetail = {
      application: hireApp,
      events: [],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [] as (typeof draft)[],
    };
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>)
      .mockResolvedValueOnce(baseDetail)
      .mockResolvedValue({ ...baseDetail, drafts: [draft] });
    generateDraft.mockResolvedValue(draft);
    updateDraft.mockResolvedValue({ ...draft, subject: 'Edited subject' });
    const originalClipboard = navigator.clipboard;
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    });
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    fireEvent.change(await screen.findByLabelText('Optional context to include'), {
      target: { value: 'I spoke to HR on Monday' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Draft follow-up' }));
    await waitFor(() =>
      expect(generateDraft).toHaveBeenCalledWith('hire_1', 'I spoke to HR on Monday')
    );
    const card = await screen.findByTestId('tracker-draft');
    expect(within(card).getByText(/Stawi never sends messages for you/)).toBeInTheDocument();
    fireEvent.change(within(card).getByLabelText('Subject'), {
      target: { value: 'Edited subject' },
    });
    fireEvent.click(within(card).getByRole('button', { name: 'Save draft edits' }));
    await waitFor(() =>
      expect(updateDraft).toHaveBeenCalledWith(
        'hire_1',
        'dr_1',
        expect.objectContaining({ subject: 'Edited subject' })
      )
    );
    fireEvent.click(within(card).getByRole('button', { name: 'Copy draft' }));
    await waitFor(() => expect(writeText).toHaveBeenCalled());
    Object.defineProperty(navigator, 'clipboard', { value: originalClipboard, configurable: true });
  });

  it('records interview details, schedules reminders and generates a grounded prep brief on request', async () => {
    fetchApps.mockResolvedValue([hireApp]);
    const interview = {
      interview_id: 'iv_1',
      application_id: 'hire_1',
      stage_type: 'technical',
      scheduled_at: '2027-01-05T15:00:00Z',
      timezone: 'UTC',
      location: 'Nairobi office',
      meeting_link: 'https://meet.example/abc',
      status: 'scheduled',
      created_at: '2026-12-31T10:00:00Z',
      updated_at: '2026-12-31T10:00:00Z',
    };
    const brief = {
      generated_at: '2026-12-31T10:00:00Z',
      role_summary: 'Operations Supervisor at Acme Logistics',
      job_snapshot: { title: 'Operations Supervisor', employer: 'Acme Logistics' },
      facts: [
        { label: 'Role', value: 'Operations Supervisor', source: 'job_posting' },
        { label: 'Employer', value: 'Acme Logistics', source: 'job_posting' },
      ],
      inferences: [
        {
          label: 'Likely evaluation areas (inference)',
          value: 'Derived from job posting',
          source: 'job_posting_keywords',
        },
      ],
      company_context: [],
      company_context_note:
        'Employer context is limited to the job posting; no external company website was fetched.',
      likely_questions: [
        {
          question: 'Tell me about your experience with logistics.',
          basis: 'job_posting',
          evidence: 'Job posting mentions logistics',
          likelihood: 'high',
          gap_note: 'No direct evidence of "logistics" was found in your CV/profile.',
          answer_outline: {
            situation: '[Choose a real example from your own experience.]',
            task: '[Describe the goal.]',
            action: '[Describe what you personally did.]',
            result: '[State the real outcome.]',
            evidence: [],
            missing: true,
          },
        },
      ],
      questions_to_ask: [
        {
          question: 'What does success look like in 90 days?',
          why: 'Clarifies expectations',
          basis: 'inference',
        },
      ],
      logistics: {
        local_time: 'Tue, 5 Jan 2027 at 15:00 UTC',
        timezone: 'UTC',
        location: 'Nairobi office',
        missing: ['Interview duration was not recorded.'],
      },
      checklist: ['Confirm the interview time in UTC.'],
      missing_evidence: ['No direct evidence of "logistics" was found in your CV/profile.'],
      disclaimers: [
        'Facts are labelled; inference is not an employer statement.',
        'No application email, message or stage is sent or changed automatically.',
      ],
    };
    const prep = {
      prep_id: 'prep_1',
      interview_id: 'iv_1',
      brief,
      status: 'active',
      generated_at: '2026-12-31T10:00:00Z',
      updated_at: '2026-12-31T10:00:00Z',
    };
    const baseDetail = {
      application: hireApp,
      events: [],
      notes: [],
      reminders: [],
      interviews: [interview],
      drafts: [],
    };
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>)
      .mockResolvedValueOnce(baseDetail)
      .mockResolvedValue({ ...baseDetail, interview_prep: prep });
    createInterview.mockResolvedValue({ interview, reminders: [], reminders_scheduled: 2 });
    generatePrep.mockResolvedValue(prep);
    updatePrep.mockResolvedValue({ ...prep, user_feedback: 'helpful' });
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const interviewSection = await screen.findByTestId('tracker-interview-section');
    expect(within(interviewSection).getByText(/technical interview/)).toBeInTheDocument();
    fireEvent.change(within(interviewSection).getByLabelText('Timezone (IANA)'), {
      target: { value: 'UTC' },
    });
    fireEvent.change(
      within(interviewSection).getByLabelText('Date and time (in the timezone below)'),
      {
        target: { value: '2027-01-05T15:00' },
      }
    );
    fireEvent.change(within(interviewSection).getByLabelText('Location'), {
      target: { value: 'Nairobi office' },
    });
    fireEvent.change(within(interviewSection).getByLabelText('Meeting link'), {
      target: { value: 'https://meet.example/abc' },
    });
    fireEvent.click(within(interviewSection).getByRole('button', { name: 'Save interview' }));
    await waitFor(() =>
      expect(createInterview).toHaveBeenCalledWith(
        'hire_1',
        expect.objectContaining({
          scheduled_at: '2027-01-05T15:00:00.000Z',
          timezone: 'UTC',
          location: 'Nairobi office',
          meeting_link: 'https://meet.example/abc',
          reminder_offsets_hours: [24, 1],
        })
      )
    );
    fireEvent.click(
      within(interviewSection).getByRole('button', { name: 'Prepare for interview' })
    );
    await waitFor(() => expect(generatePrep).toHaveBeenCalledWith('hire_1', undefined));
    const briefEl = await screen.findByTestId('interview-prep-brief');
    expect(
      within(briefEl).getByText(/Operations Supervisor at Acme Logistics/)
    ).toBeInTheDocument();
    expect(within(briefEl).getByTestId('prep-facts')).toHaveTextContent('Operations Supervisor');
    expect(within(briefEl).getByTestId('prep-inferences')).toHaveTextContent('inference');
    expect(within(briefEl).getByTestId('prep-missing-evidence')).toHaveTextContent(
      'No direct evidence'
    );
    expect(within(briefEl).getByText(/Gap note:/)).toBeInTheDocument();
    expect(
      within(briefEl).getByText(/Stawi never sends|never sent|No application email/)
    ).toBeInTheDocument();
    fireEvent.click(within(briefEl).getByRole('button', { name: 'Helpful' }));
    await waitFor(() =>
      expect(updatePrep).toHaveBeenCalledWith('hire_1', 'prep_1', { user_feedback: 'helpful' })
    );
  });

  it('captures offer details and generates guidance and reply drafts only in offer stage', async () => {
    const offerApp: api.TrackerApplication = {
      ...hireApp,
      application_id: 'offer_app',
      stage: 'offer',
      provenance: 'candidate_update',
    };
    fetchApps.mockResolvedValue([offerApp]);
    const offer = {
      offer_id: 'of_1',
      application_id: 'offer_app',
      base_salary: '180000',
      bonus: '',
      equity: '',
      benefits: 'Medical cover',
      location: '',
      start_date: '1 March 2027',
      currency: 'KES',
      notes: '',
      created_at: '2026-12-31T10:00:00Z',
      updated_at: '2026-12-31T10:00:00Z',
    };
    const guidance = {
      disclaimer: 'General guidance only — not legal or financial advice.',
      market_data_note: 'No market salary estimate is shown; Stawi does not invent a range.',
      facts: [{ label: 'Base salary', value: 'KES 180000', source: 'candidate_entered_offer' }],
      missing: ['Bonus was not entered.'],
      typically_negotiable: ['Base salary, where the employer has room within its salary band.'],
      usually_fixed: ['Pay scales set by a published grade.'],
      questions_to_ask: [
        {
          question: 'Could you send the full offer in writing?',
          why: 'Check details.',
          basis: 'inference',
        },
      ],
      script:
        'Thank you for offering me the Operations Supervisor role. The offer records KES 180000.',
    };
    const baseDetail = {
      application: offerApp,
      events: [],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
      offer,
    };
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>)
      .mockResolvedValueOnce(baseDetail)
      .mockResolvedValue({ ...baseDetail, offer: { ...offer, guidance } });
    saveOffer.mockResolvedValue(offer);
    offerGuidance.mockResolvedValue({ ...offer, guidance });
    offerDraft.mockResolvedValue({
      draft_id: 'dr_offer',
      application_id: 'offer_app',
      kind: 'offer_negotiate',
      subject: 'Regarding Operations Supervisor offer',
      body: 'Hello Acme Logistics team, ...',
      facts: ['Role: Operations Supervisor'],
      missing: ['Your name is not added automatically'],
      created_at: '2026-12-31T10:00:00Z',
      updated_at: '2026-12-31T10:00:00Z',
    });
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const section = await screen.findByTestId('tracker-offer-section');
    fireEvent.change(within(section).getByLabelText('Base salary'), {
      target: { value: '180000' },
    });
    fireEvent.change(within(section).getByLabelText('Currency'), { target: { value: 'KES' } });
    fireEvent.change(within(section).getByLabelText('Start date'), {
      target: { value: '1 March 2027' },
    });
    fireEvent.click(within(section).getByRole('button', { name: 'Save offer details' }));
    await waitFor(() =>
      expect(saveOffer).toHaveBeenCalledWith(
        'offer_app',
        expect.objectContaining({
          base_salary: '180000',
          currency: 'KES',
          start_date: '1 March 2027',
        })
      )
    );
    fireEvent.click(within(section).getByRole('button', { name: 'Get negotiation guidance' }));
    await waitFor(() => expect(offerGuidance).toHaveBeenCalledWith('offer_app'));
    const guidanceEl = await screen.findByTestId('offer-guidance');
    expect(guidanceEl).toHaveTextContent('not legal or financial advice');
    expect(guidanceEl).toHaveTextContent('KES 180000');
    expect(guidanceEl).toHaveTextContent('does not invent a range');
    fireEvent.click(within(section).getByRole('button', { name: 'Draft negotiation' }));
    await waitFor(() => expect(offerDraft).toHaveBeenCalledWith('offer_app', 'negotiate'));
  });

  it('shows verification levels and labels email-detected interviews', async () => {
    const atsApp: api.TrackerApplication = {
      ...hireApp,
      application_id: 'ats_1',
      outcome: 'interview',
      outcome_verification: 'ats_reported',
      outcome_source: 'stawi_hire',
    };
    const emailApp: api.TrackerApplication = {
      ...base,
      application_id: 'email_1',
      opportunity_id: 'external:email',
      job_title: 'Backend Engineer',
      employer: 'Acme Ltd',
      stage: 'applied',
      provenance: 'candidate',
      outcome: 'interview',
      outcome_verification: 'email_detected',
      outcome_source: 'external',
    };
    const reportedApp: api.TrackerApplication = {
      ...base,
      application_id: 'reported_1',
      opportunity_id: 'external:reported',
      job_title: 'Data Clerk',
      stage: 'not_selected',
      provenance: 'candidate',
      outcome: 'not_selected',
      outcome_verification: 'candidate_reported',
    };
    fetchApps.mockResolvedValue([atsApp, emailApp, reportedApp]);
    render(<ApplicationsPanel />);

    await screen.findByText('Operations Supervisor');
    const itemFor = (title: string): HTMLElement => {
      const item = screen.getByText(title).closest('[data-testid="application-item"]');
      expect(item).not.toBeNull();
      return item as HTMLElement;
    };

    const atsItem = itemFor('Operations Supervisor');
    expect(within(atsItem).getByTestId('outcome-verification')).toHaveTextContent(
      'Employer verified'
    );
    expect(within(atsItem).queryByTestId('outcome-detected')).toBeNull();

    const emailItem = itemFor('Backend Engineer');
    expect(within(emailItem).getByTestId('outcome-verification')).toHaveTextContent(
      'Detected from email'
    );
    expect(within(emailItem).getByTestId('outcome-detected')).toHaveTextContent(
      'Interview detected from email'
    );

    const reportedItem = itemFor('Data Clerk');
    expect(within(reportedItem).getByTestId('outcome-verification')).toHaveTextContent(/reported/i);
  });

  it('shows read-only ledger evidence in details without raw mailbox data', async () => {
    const emailApp: api.TrackerApplication = {
      ...base,
      application_id: 'email_ev',
      opportunity_id: 'external:email_ev',
      job_title: 'Backend Engineer',
      employer: 'Acme Ltd',
      stage: 'applied',
      provenance: 'candidate',
      outcome: 'interview',
      outcome_verification: 'email_detected',
      outcome_source: 'external',
    };
    fetchApps.mockResolvedValue([emailApp]);
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue({
      application: emailApp,
      events: [],
      evidence: [
        {
          evidence_id: 'ev_1',
          event_type: 'interview_recorded',
          outcome: 'interview',
          verification: 'email_detected',
          source: 'external',
          occurred_at: '2026-12-21T10:30:00Z',
          recorded_at: '2026-12-21T10:31:00Z',
          signal_id: 'sig_ev_1',
          signal_kind: 'interview_invite',
          confidence: 0.72,
          sender: 'secret@acme.test',
          body: 'SECRET_BODY',
          token: 'SECRET_TOKEN',
        },
        {
          evidence_id: 'ev_2',
          event_type: 'employer_milestone',
          outcome: 'interview',
          verification: 'ats_reported',
          source: 'stawi_hire',
          occurred_at: '2026-12-20T09:00:00Z',
          recorded_at: '2026-12-20T09:01:00Z',
        },
      ],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
    } as unknown as api.TrackerDetail);

    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const evidence = await screen.findByTestId('tracker-evidence');
    await waitFor(() =>
      expect(within(evidence).getAllByTestId('tracker-evidence-row')).toHaveLength(2)
    );

    expect(within(evidence).getByTestId('detail-outcome-verification')).toHaveTextContent(
      'Detected from email'
    );
    const rows = within(evidence).getAllByTestId('tracker-evidence-row');
    expect(rows[0]).toHaveTextContent('Interview invitation');
    expect(rows[0]).toHaveTextContent('Detected from email');
    expect(rows[0]).toHaveTextContent('72% confidence');
    expect(rows[0]).toHaveTextContent('External');
    expect(rows[1]).toHaveTextContent('Interview');
    expect(rows[1]).toHaveTextContent('Employer verified');
    expect(rows[1]).toHaveTextContent('Stawi Hire');
    expect(evidence).toHaveTextContent('Evidence is read-only');
    expect(evidence).toHaveTextContent('never mailbox content or sender addresses');

    expect(document.body.textContent).not.toContain('secret@acme.test');
    expect(document.body.textContent).not.toContain('SECRET_BODY');
    expect(document.body.textContent).not.toContain('SECRET_TOKEN');
  });

  it('shows fused milestone levels and candidate-safe conflict visibility', async () => {
    const conflictApp: api.TrackerApplication = {
      ...base,
      application_id: 'conflict_1',
      opportunity_id: 'external:conflict',
      job_title: 'Nurse',
      employer: 'Afya',
      stage: 'applied',
      provenance: 'candidate',
      outcome: 'interview',
      outcome_verification: 'ats_reported',
      outcome_source: 'stawi_hire',
      outcome_disputed: true,
      outcome_conflict: 'email_ats_disagreement',
      outcome_provisional: true,
    };
    fetchApps.mockResolvedValue([conflictApp]);
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue({
      application: conflictApp,
      events: [],
      evidence: [
        {
          evidence_id: 'ev_ats',
          event_type: 'employer_milestone',
          outcome: 'interview',
          verification: 'ats_reported',
          fused_verification: 'ats_reported',
          disputed: true,
          source: 'stawi_hire',
          occurred_at: '2026-12-21T10:00:00Z',
          recorded_at: '2026-12-21T10:01:00Z',
        },
        {
          evidence_id: 'ev_email',
          event_type: 'outcome_recorded',
          outcome: 'not_selected',
          verification: 'email_detected',
          fused_verification: 'email_detected',
          disputed: true,
          source: 'external',
          occurred_at: '2026-12-21T10:00:00Z',
          recorded_at: '2026-12-21T10:02:00Z',
          signal_id: 'sig_conflict',
          signal_kind: 'rejection',
          confidence: 0.7,
        },
      ],
      milestones: [
        {
          outcome: 'interview',
          fused_verification: 'ats_reported',
          status: 'active',
          counted: true,
          disputed: true,
          dispute_reason: 'email_ats_disagreement',
          first_occurred_at: '2026-12-21T10:00:00Z',
          latest_occurred_at: '2026-12-21T10:00:00Z',
        },
        {
          outcome: 'not_selected',
          fused_verification: 'email_detected',
          status: 'active',
          counted: true,
          disputed: true,
          dispute_reason: 'email_ats_disagreement',
          first_occurred_at: '2026-12-21T10:00:00Z',
          latest_occurred_at: '2026-12-21T10:00:00Z',
        },
      ],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
    } as unknown as api.TrackerDetail);

    render(<ApplicationsPanel />);
    const item = (await screen.findByText('Nurse')).closest(
      '[data-testid="application-item"]'
    ) as HTMLElement;
    expect(within(item).getByTestId('outcome-disputed')).toHaveTextContent('Sources disagree');

    fireEvent.click(within(item).getByRole('button', { name: 'Details' }));
    const evidence = await screen.findByTestId('tracker-evidence');
    expect(await screen.findByTestId('tracker-outcome-disputed')).toHaveTextContent(
      'Employer/platform and email sources disagree'
    );
    const milestones = await screen.findByTestId('tracker-milestones');
    expect(milestones).toHaveTextContent('Interview · Employer/platform verified · Disputed');
    expect(milestones).toHaveTextContent('Not selected · Detected from email · Disputed');
    const rows = within(evidence).getAllByTestId('tracker-evidence-row');
    expect(rows[0]).toHaveAttribute('data-disputed', 'true');
    expect(rows[1]).toHaveTextContent('Disputed');
  });

  it('confirms a detected email outcome in one tap from tracker evidence', async () => {
    const emailApp: api.TrackerApplication = {
      ...base,
      application_id: 'email_prompt',
      opportunity_id: 'external:email_prompt',
      job_title: 'Backend Engineer',
      employer: 'Acme Ltd',
      stage: 'applied',
      provenance: 'candidate',
      outcome: 'interview',
      outcome_verification: 'email_detected',
      outcome_source: 'external',
    };
    const detail = {
      application: emailApp,
      events: [],
      evidence: [
        {
          evidence_id: 'ev_prompt',
          event_type: 'interview_recorded',
          outcome: 'interview',
          verification: 'email_detected',
          source: 'external',
          occurred_at: '2026-12-21T10:30:00Z',
          recorded_at: '2026-12-21T10:31:00Z',
          signal_id: 'sig_prompt',
          signal_kind: 'interview_invite',
          confidence: 0.72,
        },
      ],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
    };
    fetchApps.mockResolvedValue([emailApp]);
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue(detail);
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const row = await screen.findByTestId('tracker-evidence-row');
    fireEvent.click(within(row).getByRole('button', { name: 'Confirm' }));
    await waitFor(() => expect(confirmEmailSignal).toHaveBeenCalledWith('sig_prompt'));
    await waitFor(() => expect(api.fetchTrackerDetail).toHaveBeenCalledTimes(2));
  });

  it('corrects a detected email outcome to the real tracker stage', async () => {
    const emailApp: api.TrackerApplication = {
      ...base,
      application_id: 'email_correct',
      opportunity_id: 'external:email_correct',
      job_title: 'Data Analyst',
      employer: 'Beta Corp',
      stage: 'applied',
      provenance: 'candidate',
      outcome: 'offer',
      outcome_verification: 'email_detected',
      outcome_source: 'external',
    };
    const detail = {
      application: emailApp,
      events: [],
      evidence: [
        {
          evidence_id: 'ev_correct',
          event_type: 'offer_recorded',
          outcome: 'offer',
          verification: 'email_detected',
          source: 'external',
          occurred_at: '2026-12-21T10:30:00Z',
          recorded_at: '2026-12-21T10:31:00Z',
          signal_id: 'sig_correct',
          signal_kind: 'offer',
          confidence: 0.75,
        },
      ],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
    };
    fetchApps.mockResolvedValue([emailApp]);
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue(detail);
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    const row = await screen.findByTestId('tracker-evidence-row');
    fireEvent.click(within(row).getByRole('button', { name: 'Correct' }));
    const select = within(row).getByLabelText('Corrected stage for Offer');
    fireEvent.change(select, { target: { value: 'not_selected' } });
    fireEvent.click(within(row).getByRole('button', { name: 'Save correction' }));
    await waitFor(() =>
      expect(correctEmailSignal).toHaveBeenCalledWith('sig_correct', 'not_selected')
    );
    await waitFor(() => expect(api.fetchTrackerDetail).toHaveBeenCalledTimes(2));
  });

  it('does not show confirm/correct controls for non-email or already handled evidence', async () => {
    const emailApp: api.TrackerApplication = {
      ...base,
      application_id: 'email_handled',
      opportunity_id: 'external:email_handled',
      job_title: 'Ops Lead',
      employer: 'Gamma Co',
      stage: 'offer',
      provenance: 'candidate',
      outcome: 'offer',
      outcome_verification: 'email_confirmed',
      outcome_source: 'external',
    };
    fetchApps.mockResolvedValue([emailApp]);
    (api.fetchTrackerDetail as ReturnType<typeof vi.fn>).mockResolvedValue({
      application: emailApp,
      events: [],
      evidence: [
        {
          evidence_id: 'ev_detected',
          event_type: 'offer_recorded',
          outcome: 'offer',
          verification: 'email_detected',
          source: 'external',
          occurred_at: '2026-12-21T10:30:00Z',
          recorded_at: '2026-12-21T10:31:00Z',
          signal_id: 'sig_done',
          signal_kind: 'offer',
        },
        {
          evidence_id: 'ev_confirmed',
          event_type: 'offer_recorded',
          outcome: 'offer',
          verification: 'email_confirmed',
          source: 'external',
          occurred_at: '2026-12-21T10:30:00Z',
          recorded_at: '2026-12-21T10:32:00Z',
          signal_id: 'sig_done',
          signal_kind: 'offer',
        },
        {
          evidence_id: 'ev_ats',
          event_type: 'employer_milestone',
          outcome: 'interview',
          verification: 'ats_reported',
          source: 'stawi_hire',
          occurred_at: '2026-12-20T09:00:00Z',
          recorded_at: '2026-12-20T09:01:00Z',
        },
        {
          evidence_id: 'ev_unlinked',
          event_type: 'offer_recorded',
          outcome: 'offer',
          verification: 'email_detected',
          source: 'external',
          occurred_at: '2026-12-21T09:00:00Z',
          recorded_at: '2026-12-21T09:01:00Z',
        },
      ],
      notes: [],
      reminders: [],
      interviews: [],
      drafts: [],
    });
    render(<ApplicationsPanel />);
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }));
    await waitFor(() => expect(screen.getAllByTestId('tracker-evidence-row')).toHaveLength(4));
    expect(screen.queryAllByTestId('tracker-evidence-actions')).toHaveLength(0);
  });
});
