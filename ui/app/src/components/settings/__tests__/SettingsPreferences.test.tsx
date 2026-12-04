import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/preferences';
import type { MePreferences } from '@/api/preferences';
import { SettingsPreferences } from '@/components/settings/SettingsPreferences';
import { SettingsPage } from '@/components/settings/SettingsPage';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/preferences', () => ({ fetchPreferences: vi.fn(), updatePreferences: vi.fn() }));
vi.mock('@/api/profile', () => ({
  fetchNotificationPrefs: vi.fn(() => new Promise(() => {})),
  updateNotificationPrefs: vi.fn(),
}));

const languages = [
  { code: 'en', name: 'English' },
  { code: 'sw', name: 'Kiswahili' },
  { code: 'fr', name: 'Français' },
];

function prefs(over: Partial<MePreferences>): MePreferences {
  return {
    preferred_currency: '',
    preferred_language: '',
    country: 'KE',
    currency_options: [
      { currency: 'KES', methods: ['mobile_money'], display: 'KES 1,300' },
      { currency: 'USD', methods: ['card'], display: 'US$10' },
    ],
    language_options: languages,
    messages_language: 'en',
    ...over,
  };
}

function renderWithClient(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  toast.mockReset();
  vi.mocked(api.fetchPreferences).mockReset();
  vi.mocked(api.updatePreferences).mockReset();
});

describe('SettingsPreferences', () => {
  it('offers the local currencies and saves the choice', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs({ preferred_language: 'sw' }));
    vi.mocked(api.updatePreferences).mockResolvedValue(
      prefs({ preferred_currency: 'USD', preferred_language: 'fr' })
    );
    renderWithClient(<SettingsPreferences />);

    const group = await screen.findByRole('group', { name: 'Currency' });
    expect(group).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: /No preference/ })).toBeChecked();
    fireEvent.click(screen.getByRole('radio', { name: /^USD \(US\$10 a month\)/ }));

    const select = screen.getByRole('combobox', { name: 'Language' });
    expect(select).toHaveValue('sw');
    expect(select).toHaveAccessibleDescription(/in English for now/);
    fireEvent.change(select, { target: { value: 'fr' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));
    await waitFor(() =>
      expect(api.updatePreferences).toHaveBeenCalledWith({
        preferred_currency: 'USD',
        preferred_language: 'fr',
      })
    );
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.any(String), 'success'));
  });

  it('shows the only currency as text where just one is offered', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(
      prefs({
        country: 'NG',
        currency_options: [{ currency: 'NGN', methods: ['card'], display: 'NGN 15,000' }],
      })
    );
    renderWithClient(<SettingsPreferences />);
    const single = await screen.findByTestId('currency-single');
    expect(single).toHaveTextContent('charged in NGN (NGN 15,000 a month)');
    expect(screen.queryByRole('radio')).toBeNull();
  });

  it('keeps a currency saved elsewhere unless the visitor changes it', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(
      prefs({
        country: 'US',
        preferred_currency: 'KES',
        currency_options: [{ currency: 'USD', methods: ['card'], display: 'US$10' }],
      })
    );
    vi.mocked(api.updatePreferences).mockResolvedValue(
      prefs({ preferred_currency: 'KES', preferred_language: 'en' })
    );
    renderWithClient(<SettingsPreferences />);
    expect(await screen.findByTestId('currency-elsewhere')).toHaveTextContent('KES');
    fireEvent.change(screen.getByRole('combobox', { name: 'Language' }), {
      target: { value: 'en' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));
    await waitFor(() =>
      expect(api.updatePreferences).toHaveBeenCalledWith({ preferred_language: 'en' })
    );
  });

  it('says so when saving fails', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs({}));
    vi.mocked(api.updatePreferences).mockRejectedValue(new Error('400 currency_not_offered'));
    renderWithClient(<SettingsPreferences />);
    fireEvent.click(await screen.findByRole('button', { name: 'Save preferences' }));
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.any(String), 'error'));
  });

  it('reports a load failure', async () => {
    vi.mocked(api.fetchPreferences).mockRejectedValue(new Error('502'));
    renderWithClient(<SettingsPreferences />);
    expect(await screen.findByRole('alert')).toHaveTextContent("couldn't load your preferences");
  });
});

describe('SettingsPage', () => {
  it('has a Payments & language tab', async () => {
    vi.mocked(api.fetchPreferences).mockResolvedValue(prefs({}));
    renderWithClient(
      <SettingsPage
        t={(k, f) => (k === 'settings.sectionPayments' ? 'Payments & language' : (f ?? k))}
      />
    );
    fireEvent.click(screen.getByRole('tab', { name: 'Payments & language' }));
    expect(await screen.findByRole('group', { name: 'Currency' })).toBeInTheDocument();
  });
});
