import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/preferences';
import type { MePreferences } from '@/api/preferences';
import { SettingsPreferences } from '@/components/settings/SettingsPreferences';
import { I18nProvider, LANG_STORAGE_KEY } from '@/i18n/I18nProvider';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/preferences', () => ({ fetchPreferences: vi.fn(), updatePreferences: vi.fn() }));

function prefs(over: Partial<MePreferences> = {}): MePreferences {
  return {
    preferred_currency: '',
    preferred_language: '',
    country: 'KE',
    currency_options: [{ currency: 'KES', methods: ['mobile_money'] }],
    language_options: [
      { code: 'en', name: 'English' },
      { code: 'sw', name: 'Kiswahili' },
    ],
    messages_language: 'en',
    active_job_limit: 1,
    max_active_job_limit: 5,
    active_jobs_in_use: 0,
    ...over,
  };
}

function renderPanel() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nProvider>
      <QueryClientProvider client={client}>
        <SettingsPreferences />
      </QueryClientProvider>
    </I18nProvider>
  );
}

beforeEach(() => {
  localStorage.clear();
  toast.mockReset();
  vi.mocked(api.fetchPreferences).mockReset();
  vi.mocked(api.updatePreferences).mockReset();
  vi.mocked(api.fetchPreferences).mockResolvedValue(prefs());
});

afterEach(() => {
  localStorage.clear();
  document.documentElement.lang = '';
});

describe('SettingsPreferences UI language', () => {
  it('defaults to English and switches the interface to Kiswahili immediately', async () => {
    renderPanel();
    const picker = await screen.findByRole('combobox', { name: 'UI language' });
    expect(picker).toHaveValue('en');

    fireEvent.change(picker, { target: { value: 'sw' } });

    expect(localStorage.getItem(LANG_STORAGE_KEY)).toBe('sw');
    expect(document.documentElement.lang).toBe('sw');
    expect(screen.getByRole('combobox', { name: 'Lugha ya tovuti' })).toHaveValue('sw');
    expect(screen.getByRole('button', { name: 'Hifadhi mapendeleo' })).toBeInTheDocument();
    // The message-language choice is separate and still available.
    expect(screen.getByRole('combobox', { name: 'Lugha' })).toBeInTheDocument();
  });

  it('keeps the chosen interface language after the panel remounts', async () => {
    const first = renderPanel();
    fireEvent.change(await screen.findByRole('combobox', { name: 'UI language' }), {
      target: { value: 'sw' },
    });
    first.unmount();

    renderPanel();
    expect(await screen.findByRole('combobox', { name: 'Lugha ya tovuti' })).toHaveValue('sw');
    expect(screen.getByRole('heading', { name: 'Malipo na lugha' })).toBeInTheDocument();
  });
});
