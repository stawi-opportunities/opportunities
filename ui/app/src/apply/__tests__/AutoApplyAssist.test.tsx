import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { AutoApplyAssist } from '../AutoApplyAssist';
import * as api from '@/api/applications';
import type { OpportunitySnapshot } from '@/types/snapshot';

vi.mock('@/api/applications', async (orig) => {
  const actual = await orig<typeof import('@/api/applications')>();
  return {
    ...actual,
    fetchAutoApplyPreferences: vi.fn(),
    updateAutoApplyPreferences: vi.fn(),
    planAutoApply: vi.fn(),
    submitAutoApply: vi.fn(),
  };
});

const snap = {
  kind: 'job',
  id: 'opp-1',
  slug: 'house-help-kisumu',
  title: 'House help',
  issuing_entity: 'Acme',
  attributes: { apply_channel: 'stawi_post', ats_job_id: 'job-1' },
} as unknown as OpportunitySnapshot;

const prefs = api.fetchAutoApplyPreferences as ReturnType<typeof vi.fn>;
const updatePrefs = api.updateAutoApplyPreferences as ReturnType<typeof vi.fn>;
const plan = api.planAutoApply as ReturnType<typeof vi.fn>;
const submit = api.submitAutoApply as ReturnType<typeof vi.fn>;

const internalPlan = {
  opportunity_id: 'opp-1',
  job_id: 'job-1',
  job_title: 'House help',
  employer: 'Acme',
  target_kind: 'stawi_cv',
  adapter_key: 'stawi_cv',
  mode: 'auto_submit' as const,
  eligible: true,
  apply_url: '',
  instructions: '',
  required_info: ['Explicit consent to share your profile and application with the employer'],
  required_documents: ['Stawi CV profile (experience, skills, education)'],
  missing: ['Your name'],
  warnings: ['This is a Stawi CV job.'],
  consent_required: true,
  confirmation_required: true,
  consent_version: 'application_submit_v1',
  capabilities: {
    key: 'stawi_cv',
    kind: 'stawi_cv',
    modes: ['auto_submit'],
    supports_server_submit: true,
    requires_consent: true,
    requires_confirmation: true,
    third_party_credentials: false,
    browser_automation: false,
  },
  pack: { name: 'Amina', headline: 'House help', skills: ['Cooking', 'Cleaning'] },
  opted_in: true,
  consent_recorded: true,
};

beforeEach(() => {
  vi.clearAllMocks();
  prefs.mockResolvedValue({ enabled: true, consent_version: 'application_submit_v1' });
  plan.mockResolvedValue(internalPlan);
  submit.mockResolvedValue({
    attempt_id: 'attempt_1',
    opportunity_id: 'opp-1',
    job_title: 'House help',
    adapter_key: 'stawi_cv',
    mode: 'auto_submit',
    status: 'submitted',
    application_id: 'app_1',
    result: { submitted: true, created: true },
    created_at: '2026-12-31T12:00:00Z',
    updated_at: '2026-12-31T12:00:00Z',
    events: [],
  });
});

describe('AutoApplyAssist', () => {
  it('loads nothing until the seeker asks for a preview, then confirms explicitly', async () => {
    const { container } = render(<AutoApplyAssist snap={snap} />);
    expect(container.querySelector('details')).not.toHaveAttribute('open');
    expect(plan).not.toHaveBeenCalled();
    expect(submit).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('auto-apply-preview'));
    await screen.findByTestId('auto-apply-plan');
    expect(plan).toHaveBeenCalledWith('opp-1');
    expect(prefs).toHaveBeenCalled();
    expect(screen.getByText(/Submit through Stawi CV/)).toBeInTheDocument();
    expect(screen.getByText('Your name')).toBeInTheDocument();
    expect(screen.getByTestId('auto-apply-pack')).toHaveTextContent('Amina');
    expect(screen.getByTestId('auto-apply-submit')).toBeDisabled();

    fireEvent.click(screen.getByTestId('auto-apply-confirm'));
    fireEvent.change(screen.getByTestId('auto-apply-note'), {
      target: { value: 'Available Monday' },
    });
    fireEvent.click(screen.getByTestId('auto-apply-submit'));
    await screen.findByTestId('auto-apply-done');
    expect(submit).toHaveBeenCalledWith(
      expect.objectContaining({
        opportunity_id: 'opp-1',
        confirmed: true,
        consent: true,
        cover_note: 'Available Monday',
        idempotency_key: expect.stringMatching(/^auto_/),
      })
    );
    expect(screen.getByText('Application submitted.')).toBeInTheDocument();
    expect(screen.getByTestId('auto-apply-tracker-link')).toHaveAttribute(
      'href',
      '/dashboard/#applications'
    );
  });

  it('requires opt-in consent before the confirm form is shown', async () => {
    prefs.mockResolvedValue({ enabled: false });
    plan.mockResolvedValue({ ...internalPlan, opted_in: false, consent_recorded: false });
    updatePrefs.mockResolvedValue({ enabled: true, consent_version: 'application_submit_v1' });
    render(<AutoApplyAssist snap={snap} />);
    fireEvent.click(screen.getByTestId('auto-apply-preview'));
    await screen.findByTestId('auto-apply-enable');
    expect(screen.queryByTestId('auto-apply-submit')).toBeNull();

    fireEvent.click(screen.getByTestId('auto-apply-enable'));
    await waitFor(() =>
      expect(updatePrefs).toHaveBeenCalledWith({
        enabled: true,
        accept: true,
        consent_version: 'application_submit_v1',
      })
    );
    plan.mockResolvedValue(internalPlan);
    await waitFor(() => expect(plan).toHaveBeenCalledTimes(2));
  });

  it('shows an honest external prepare result and never claims submission', async () => {
    plan.mockResolvedValue({
      ...internalPlan,
      mode: 'external_deeplink',
      target_kind: 'external',
      adapter_key: 'external',
      apply_url: 'https://careers.example/jobs/9',
      warnings: ['This is an external job. Stawi CV does not submit the application for you.'],
      capabilities: {
        ...internalPlan.capabilities,
        key: 'external',
        kind: 'external',
        modes: ['external_deeplink'],
        supports_server_submit: false,
      },
    });
    submit.mockResolvedValue({
      attempt_id: 'attempt_2',
      opportunity_id: 'opp-1',
      job_title: 'House help',
      adapter_key: 'external',
      mode: 'external_deeplink',
      status: 'external_deeplink',
      result: {
        submitted: false,
        created: false,
        apply_url: 'https://careers.example/jobs/9',
        message:
          'Your pack is ready. Open the employer page to apply; Stawi CV did not submit anything.',
      },
      created_at: '2026-12-31T12:00:00Z',
      updated_at: '2026-12-31T12:00:00Z',
      events: [],
    });
    render(<AutoApplyAssist snap={snap} />);
    fireEvent.click(screen.getByTestId('auto-apply-preview'));
    await screen.findByTestId('auto-apply-plan');
    expect(screen.getByText(/Prepare pack and open the employer page/)).toBeInTheDocument();
    expect(screen.getByText(/does not submit the application for you/)).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('auto-apply-confirm'));
    fireEvent.click(screen.getByTestId('auto-apply-submit'));
    await screen.findByTestId('auto-apply-done');
    expect(screen.getByTestId('auto-apply-done')).toHaveAttribute(
      'data-status',
      'external_deeplink'
    );
    expect(screen.getByTestId('auto-apply-external-link')).toHaveAttribute(
      'href',
      'https://careers.example/jobs/9'
    );
    expect(screen.queryByText('Application submitted.')).toBeNull();
  });
});
