import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/hireStories';
import { SettingsHireStories } from '@/components/settings/SettingsHireStories';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/hireStories', () => ({
  fetchHireStoryConsent: vi.fn(),
  grantHireStoryConsent: vi.fn(),
  withdrawHireStoryConsent: vi.fn(),
}));

const CONSENT_TEXT =
  'I agree that Stawi CV may publish a short, factual hire story about this hire on its public website and share it as described here.';

function state(over: Partial<api.HireStoryConsentState> = {}): api.HireStoryConsentState {
  return {
    consent_version: '2027-01-02',
    consent_text: CONSENT_TEXT,
    allowed_fields: ['job_title', 'employer'],
    display_modes: ['anonymous', 'initials', 'first_name'],
    outcomes: [
      {
        application_id: 'app_1',
        job_title: 'Operations Supervisor',
        employer: 'Acme Logistics',
        outcome: 'hired',
        outcome_verification: 'ats_reported',
      },
    ],
    ...over,
  };
}

function consentRecord(over: Partial<api.HireStoryConsent> = {}): api.HireStoryConsent {
  return {
    consent_id: 'cns_1',
    version: 1,
    consent_version: '2027-01-02',
    consent_text: CONSENT_TEXT,
    consent_at: '2027-01-02T09:00:00Z',
    display_mode: 'initials',
    allowed_fields: ['job_title'],
    outcome: 'hired',
    application_id: 'app_1',
    ...over,
  };
}

function renderPanel() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <SettingsHireStories />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  toast.mockReset();
  vi.mocked(api.fetchHireStoryConsent).mockReset();
  vi.mocked(api.grantHireStoryConsent).mockReset();
  vi.mocked(api.withdrawHireStoryConsent).mockReset();
});

describe('SettingsHireStories', () => {
  it('truthfully says there is nothing to share until a verified hired outcome exists', async () => {
    vi.mocked(api.fetchHireStoryConsent).mockResolvedValue(state({ outcomes: [] }));
    renderPanel();

    expect(await screen.findByText(/no verified hire to share yet/i)).toBeInTheDocument();
    expect(screen.getByText(/never publish a story without your consent/i)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'See published hire stories' })).toHaveAttribute(
      'href',
      '/stories/'
    );
  });

  it('requires the seeker to read and agree before giving explicit consent', async () => {
    vi.mocked(api.fetchHireStoryConsent)
      .mockResolvedValueOnce(state())
      .mockResolvedValueOnce(
        state({ outcomes: [{ ...state().outcomes[0]!, consent: consentRecord() }] })
      );
    vi.mocked(api.grantHireStoryConsent).mockResolvedValue(consentRecord());
    renderPanel();

    expect(await screen.findByText('Operations Supervisor')).toBeInTheDocument();
    expect(screen.getByText('Acme Logistics')).toBeInTheDocument();
    expect(screen.getByTestId('hire-story-consent-text')).toHaveTextContent(CONSENT_TEXT);

    const give = screen.getByRole('button', { name: 'Give consent' });
    expect(give).toBeDisabled();
    fireEvent.click(screen.getByRole('radio', { name: 'Show my initials' }));
    expect(give).toBeDisabled();

    fireEvent.click(screen.getByRole('checkbox', { name: /I have read and agree/i }));
    expect(give).toBeEnabled();
    fireEvent.click(give);

    await waitFor(() =>
      expect(api.grantHireStoryConsent).toHaveBeenCalledWith('app_1', {
        consent_version: '2027-01-02',
        display_mode: 'initials',
        allowed_fields: ['job_title'],
      })
    );
    expect(toast).toHaveBeenCalledWith(
      'Consent saved. We will only publish the details you allowed.',
      'success'
    );
  });

  it('shows an active consent and lets the seeker withdraw it', async () => {
    const active = consentRecord();
    vi.mocked(api.fetchHireStoryConsent)
      .mockResolvedValueOnce(state({ outcomes: [{ ...state().outcomes[0]!, consent: active }] }))
      .mockResolvedValueOnce(
        state({
          outcomes: [
            {
              ...state().outcomes[0]!,
              consent: consentRecord({ withdrawn_at: '2027-01-03T10:00:00Z' }),
            },
          ],
        })
      );
    vi.mocked(api.withdrawHireStoryConsent).mockResolvedValue(
      consentRecord({ withdrawn_at: '2027-01-03T10:00:00Z' })
    );
    renderPanel();

    expect(await screen.findByTestId('hire-story-consent-active-app_1')).toHaveTextContent(
      /Consent given 2 Jan 2027 \(version 1\)/
    );
    expect(screen.getByText(/shown: Job title/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Withdraw consent' }));

    await waitFor(() => expect(api.withdrawHireStoryConsent).toHaveBeenCalledWith('app_1'));
    expect(toast).toHaveBeenCalledWith(
      'Consent withdrawn. Any published story has been removed.',
      'success'
    );
  });

  it('keeps the withdrawn record and offers fresh consent after withdrawal', async () => {
    vi.mocked(api.fetchHireStoryConsent).mockResolvedValue(
      state({
        outcomes: [
          {
            ...state().outcomes[0]!,
            consent: consentRecord({
              withdrawn_at: '2027-01-03T10:00:00Z',
              display_mode: 'anonymous',
              allowed_fields: ['employer'],
            }),
          },
        ],
      })
    );
    renderPanel();

    expect(await screen.findByTestId('hire-story-withdrawn-app_1')).toHaveTextContent(
      /Consent withdrawn 3 Jan 2027\. Any published story has been removed\./
    );
    expect(screen.getByRole('button', { name: 'Give consent' })).toBeInTheDocument();
  });

  it('shows a load error the seeker can retry', async () => {
    vi.mocked(api.fetchHireStoryConsent)
      .mockRejectedValueOnce(new Error('503'))
      .mockResolvedValueOnce(state({ outcomes: [] }));
    renderPanel();

    expect(await screen.findByRole('alert')).toHaveTextContent(
      /could not load your hire story consent/i
    );
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText(/no verified hire to share yet/i)).toBeInTheDocument();
  });

  it('keeps the form usable and says so when saving fails', async () => {
    vi.mocked(api.fetchHireStoryConsent).mockResolvedValue(state());
    vi.mocked(api.grantHireStoryConsent).mockRejectedValue(new Error('502'));
    renderPanel();

    fireEvent.click(await screen.findByRole('checkbox', { name: /I have read and agree/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Give consent' }));
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith(
        'We could not save your consent. Please try again.',
        'error'
      )
    );
  });
});
