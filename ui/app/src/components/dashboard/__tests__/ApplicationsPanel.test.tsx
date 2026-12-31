import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { ApplicationsPanel } from '../ApplicationsPanel';
import * as api from '@/api/applications';

vi.mock('@/api/candidates', () => ({
  setApplicationStage: vi.fn(),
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
  };
});

const fetchApps = api.fetchTrackerApplications as ReturnType<typeof vi.fn>;
const createExternal = api.createExternalApplication as ReturnType<typeof vi.fn>;
const confirmApp = api.confirmTrackerApplication as ReturnType<typeof vi.fn>;
const patchApp = api.patchTrackerApplication as ReturnType<typeof vi.fn>;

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
  });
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
});
