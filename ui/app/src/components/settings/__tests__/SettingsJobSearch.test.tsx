import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/preferences';
import type { MePreferences } from '@/api/preferences';
import { SettingsJobSearch } from '@/components/settings/SettingsJobSearch';
import { SettingsPage } from '@/components/settings/SettingsPage';
import { CATALOG, type StringKey } from '@/i18n/strings';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/preferences', () => ({ fetchPreferences: vi.fn(), updatePreferences: vi.fn() }));
vi.mock('@/api/profile', () => ({
  fetchNotificationPrefs: vi.fn(() => new Promise(() => {})),
  updateNotificationPrefs: vi.fn(),
}));

function prefs(over: Partial<MePreferences> = {}): MePreferences {
  return {
    preferred_currency: '',
    preferred_language: '',
    country: 'KE',
    currency_options: [
      { currency: 'KES', methods: ['mobile_money'] },
      { currency: 'USD', methods: ['card'] },
    ],
    language_options: [{ code: 'en', name: 'English' }],
    messages_language: 'en',
    active_job_limit: 1,
    max_active_job_limit: 5,
    active_jobs_in_use: 0,
    ...over,
  };
}

const t = (k: StringKey, fallback?: string) => CATALOG.en[k] ?? fallback ?? k;

function renderWithClient(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  toast.mockReset();
  vi.mocked(api.fetchPreferences).mockReset();
  vi.mocked(api.updatePreferences).mockReset();
});

describe('SettingsJobSearch', () => {
  it('shows the current active-job limit, slot usage and plain-language explanation', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(
      prefs({ active_job_limit: 2, active_jobs_in_use: 1 })
    );
    renderWithClient(<SettingsJobSearch t={t} />);

    const input = await screen.findByRole('spinbutton', { name: 'Active jobs at a time' });
    expect(input).toHaveValue(2);
    expect(input).toHaveAttribute('min', '1');
    expect(input).toHaveAttribute('max', '5');
    expect(screen.getByTestId('active-jobs-usage')).toHaveTextContent('1 of 2');
    expect(screen.getByText(/up to 2 jobs at a time/)).toBeInTheDocument();
  });

  it('saves a raised limit through the preferences API', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs());
    vi.mocked(api.updatePreferences).mockResolvedValue(prefs({ active_job_limit: 3 }));
    renderWithClient(<SettingsJobSearch t={t} />);

    const input = await screen.findByRole('spinbutton', { name: 'Active jobs at a time' });
    fireEvent.change(input, { target: { value: '3' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save job search settings' }));

    await waitFor(() =>
      expect(api.updatePreferences).toHaveBeenCalledWith({ active_job_limit: 3 })
    );
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith('Job search preferences saved.', 'success')
    );
  });

  it('validates the range before saving and explains it', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs());
    renderWithClient(<SettingsJobSearch t={t} />);

    const input = await screen.findByRole('spinbutton', { name: 'Active jobs at a time' });
    const save = screen.getByRole('button', { name: 'Save job search settings' });

    fireEvent.change(input, { target: { value: '0' } });
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Choose a whole number from 1 to 5.'
    );
    expect(save).toBeDisabled();
    fireEvent.click(save);
    expect(api.updatePreferences).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: '6' } });
    expect(screen.getByRole('alert')).toHaveTextContent('Choose a whole number from 1 to 5.');
    expect(save).toBeDisabled();

    fireEvent.change(input, { target: { value: '2' } });
    expect(screen.queryByRole('alert')).toBeNull();
    expect(save).toBeEnabled();
  });

  it('explains when existing active jobs exceed a lowered limit without hiding them', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(
      prefs({ active_job_limit: 1, active_jobs_in_use: 3 })
    );
    renderWithClient(<SettingsJobSearch t={t} />);

    expect(await screen.findByTestId('active-jobs-usage')).toHaveTextContent('3 of 1');
    expect(screen.getByText(/more active jobs than your new limit/)).toBeInTheDocument();
    expect(screen.getByText(/never deletes jobs you saved or applied to/)).toBeInTheDocument();
  });

  it('reports a load failure with a retry', async () => {
    vi.mocked(api.fetchPreferences).mockRejectedValue(new Error('502'));
    renderWithClient(<SettingsJobSearch t={t} />);
    expect(await screen.findByRole('alert')).toHaveTextContent(/could not load your job search/);
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument();
  });

  it('adds a Job search tab in Settings', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs());
    renderWithClient(<SettingsPage t={t} />);
    const tab = screen.getByRole('tab', { name: 'Job search' });
    fireEvent.click(tab);
    expect(
      await screen.findByRole('spinbutton', { name: 'Active jobs at a time' })
    ).toBeInTheDocument();
  });
});
