import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/profile';
import type { NotificationPrefs } from '@/api/profile';
import { SettingsNotifications } from '@/components/settings/SettingsNotifications';
import { CATALOG, type StringKey } from '@/i18n/strings';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/profile', () => ({
  fetchNotificationPrefs: vi.fn(),
  updateNotificationPrefs: vi.fn(),
}));

function prefs(over: Partial<NotificationPrefs> = {}): NotificationPrefs {
  return {
    email_digest: 'weekly',
    match_alerts: false,
    weekly_summary: true,
    marketing_emails: false,
    whatsapp: true,
    sms: true,
    channels_chosen: false,
    ...over,
  };
}

function renderSettings(
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
) {
  return render(
    <QueryClientProvider client={client}>
      <SettingsNotifications t={(k: StringKey, f?: string) => CATALOG.en[k] ?? f ?? k} />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  toast.mockReset();
  vi.mocked(api.fetchNotificationPrefs).mockReset();
  vi.mocked(api.updateNotificationPrefs).mockReset();
  vi.mocked(api.updateNotificationPrefs).mockResolvedValue({ ok: true });
});

describe('SettingsNotifications — messages on your phone', () => {
  it('shows WhatsApp and SMS as labelled switches with the seeker’s choice', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp: false, sms: true, channels_chosen: true })
    );
    renderSettings();

    const group = await screen.findByRole('group', { name: 'Messages on your phone' });
    expect(group).toBeInTheDocument();
    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    const sms = screen.getByRole('switch', { name: 'SMS (text message)' });
    await waitFor(() => expect(wa).toHaveAttribute('aria-checked', 'false'));
    expect(sms).toHaveAttribute('aria-checked', 'true');
    expect(wa).toHaveAccessibleDescription(/WhatsApp/);
    expect(sms).toHaveAccessibleDescription(/any phone/);
  });

  it('says when the seeker has not chosen yet, and does not record a choice on save', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ whatsapp: true, sms: true }));
    renderSettings();

    expect(await screen.findByText(/You have not chosen yet/)).toBeInTheDocument();
    const save = screen.getByRole('button', { name: 'Save preferences' });
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(api.updateNotificationPrefs).toHaveBeenCalled());
    const sent = vi.mocked(api.updateNotificationPrefs).mock.calls[0]![0];
    expect(sent).not.toHaveProperty('whatsapp');
    expect(sent).not.toHaveProperty('sms');
  });

  it('saves both channels once the seeker flips one', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ whatsapp: true, sms: true }));
    renderSettings();

    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    // The switches start on before the settings load; wait for the load.
    await waitFor(() => expect(wa).toBeEnabled());
    expect(wa).toHaveAttribute('aria-checked', 'true');
    fireEvent.click(wa);
    expect(wa).toHaveAttribute('aria-checked', 'false');
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));

    await waitFor(() =>
      expect(api.updateNotificationPrefs).toHaveBeenCalledWith(
        expect.objectContaining({ whatsapp: false, sms: true })
      )
    );
  });

  it('warns that only email is left when both phone channels are off', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp: false, sms: false, channels_chosen: true })
    );
    renderSettings();

    expect(await screen.findByText(/only by email/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('switch', { name: 'SMS (text message)' }));
    expect(screen.queryByText(/only by email/)).not.toBeInTheDocument();
  });

  it('makes the email switches real switches too', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ match_alerts: true }));
    renderSettings();

    const alerts = await screen.findByRole('switch', { name: 'Instant match alerts' });
    await waitFor(() => expect(alerts).toHaveAttribute('aria-checked', 'true'));
    expect(screen.getByRole('switch', { name: 'Job / match summaries' })).toBeInTheDocument();
    expect(screen.getByRole('switch', { name: 'Marketing emails' })).toBeInTheDocument();
  });

  it('shows the saved choice when the seeker comes back to the tab', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ whatsapp: true, sms: true }));
    vi.mocked(api.updateNotificationPrefs).mockResolvedValue({
      ok: true,
      ...prefs({ whatsapp: false, sms: true, channels_chosen: true }),
    });
    const first = renderSettings(client);
    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeEnabled()
    );
    fireEvent.click(wa);
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith('Notification preferences saved.', 'success')
    );
    first.unmount();

    renderSettings(client);
    const again = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() => expect(again).toHaveAttribute('aria-checked', 'false'));
    expect(screen.queryByText(/You have not chosen yet/)).not.toBeInTheDocument();
  });

  it('cannot change or save the phone channels when they failed to load', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockRejectedValue(new Error('503'));
    renderSettings();

    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeDisabled()
    );
    expect(wa).toBeDisabled();
    expect(screen.getByRole('switch', { name: 'SMS (text message)' })).toBeDisabled();
  });
});

describe('SettingsNotifications — instant match alerts', () => {
  it('shows a subscriber’s alerts on by default and says they are on for subscribers', async () => {
    // The server reports the setting in effect: on for a subscriber who
    // never chose.
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ match_alerts: true }));
    renderSettings();

    const alerts = await screen.findByRole('switch', { name: 'Instant match alerts' });
    await waitFor(() => expect(alerts).toHaveAttribute('aria-checked', 'true'));
    expect(alerts).toHaveAccessibleDescription(/On for subscribers/);
    expect(alerts).toHaveAccessibleDescription(/best new match/);
  });

  it('does not send the alerts setting when the seeker did not flip it', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ match_alerts: false }));
    renderSettings();

    const save = await screen.findByRole('button', { name: 'Save preferences' });
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(screen.getByRole('switch', { name: 'Marketing emails' }));
    fireEvent.click(save);

    await waitFor(() => expect(api.updateNotificationPrefs).toHaveBeenCalled());
    const sent = vi.mocked(api.updateNotificationPrefs).mock.calls[0]![0];
    expect(sent).toMatchObject({ marketing_emails: true });
    expect(sent).not.toHaveProperty('match_alerts');
  });

  it('shows a free seeker’s alerts off', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ match_alerts: false }));
    renderSettings();

    const alerts = await screen.findByRole('switch', { name: 'Instant match alerts' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeEnabled()
    );
    expect(alerts).toHaveAttribute('aria-checked', 'false');
  });

  it('saves a subscriber’s choice to turn alerts off, and keeps it off', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(prefs({ match_alerts: true }));
    vi.mocked(api.updateNotificationPrefs).mockResolvedValue({
      ok: true,
      ...prefs({ match_alerts: false }),
    });
    const first = renderSettings(client);

    const alerts = await screen.findByRole('switch', { name: 'Instant match alerts' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeEnabled()
    );
    fireEvent.click(alerts);
    expect(alerts).toHaveAttribute('aria-checked', 'false');
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));
    await waitFor(() =>
      expect(api.updateNotificationPrefs).toHaveBeenCalledWith(
        expect.objectContaining({ match_alerts: false })
      )
    );
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith('Notification preferences saved.', 'success')
    );
    first.unmount();

    renderSettings(client);
    const again = await screen.findByRole('switch', { name: 'Instant match alerts' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeEnabled()
    );
    expect(again).toHaveAttribute('aria-checked', 'false');
  });
});

describe('SettingsNotifications — phone channels not live yet', () => {
  it('shows both phone channels as coming soon, off and locked, with email as the route', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp: true, sms: true, whatsapp_available: false, sms_available: false })
    );
    renderSettings();

    expect(await screen.findByText(/Messages on your phone are coming soon/)).toBeInTheDocument();
    const wa = screen.getByRole('switch', { name: 'WhatsApp' });
    const sms = screen.getByRole('switch', { name: 'SMS (text message)' });
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save preferences' })).toBeEnabled()
    );
    expect(wa).toHaveAttribute('aria-checked', 'false');
    expect(sms).toHaveAttribute('aria-checked', 'false');
    expect(wa).toBeDisabled();
    expect(sms).toBeDisabled();
    expect(wa).toHaveAccessibleDescription(/send these to your email/);
    expect(screen.queryByText(/You have not chosen yet/)).not.toBeInTheDocument();
  });

  it('saves the email settings without recording a phone choice', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp_available: false, sms_available: false })
    );
    renderSettings();

    const save = await screen.findByRole('button', { name: 'Save preferences' });
    await waitFor(() => expect(save).toBeEnabled());
    fireEvent.click(save);

    await waitFor(() => expect(api.updateNotificationPrefs).toHaveBeenCalled());
    const sent = vi.mocked(api.updateNotificationPrefs).mock.calls[0]![0];
    expect(sent).not.toHaveProperty('whatsapp');
    expect(sent).not.toHaveProperty('sms');
  });

  it('offers only the live channel when one is live', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp: true, sms: true, whatsapp_available: true, sms_available: false })
    );
    renderSettings();

    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() => expect(wa).toBeEnabled());
    expect(wa).toHaveAttribute('aria-checked', 'true');
    const sms = screen.getByRole('switch', { name: 'SMS (text message)' });
    expect(sms).toBeDisabled();
    expect(sms).toHaveAttribute('aria-checked', 'false');
    expect(screen.queryByText(/Messages on your phone are coming soon/)).not.toBeInTheDocument();
  });

  it('never saves a locked channel as on', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({ whatsapp: true, sms: true, whatsapp_available: true, sms_available: false })
    );
    renderSettings();

    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() => expect(wa).toBeEnabled());
    fireEvent.click(wa);
    fireEvent.click(wa);
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));

    await waitFor(() => expect(api.updateNotificationPrefs).toHaveBeenCalled());
    const sent = vi.mocked(api.updateNotificationPrefs).mock.calls[0]![0];
    expect(sent.whatsapp).toBe(true);
    expect(sent.sms).toBe(false);
  });

  it('keeps a saved opt-in for a locked channel when saving', async () => {
    vi.mocked(api.fetchNotificationPrefs).mockResolvedValue(
      prefs({
        whatsapp: true,
        sms: true,
        channels_chosen: true,
        whatsapp_available: true,
        sms_available: false,
      })
    );
    renderSettings();

    const wa = await screen.findByRole('switch', { name: 'WhatsApp' });
    await waitFor(() => expect(wa).toBeEnabled());
    fireEvent.click(wa);
    fireEvent.click(screen.getByRole('button', { name: 'Save preferences' }));

    await waitFor(() => expect(api.updateNotificationPrefs).toHaveBeenCalled());
    const sent = vi.mocked(api.updateNotificationPrefs).mock.calls[0]![0];
    expect(sent.whatsapp).toBe(false);
    expect(sent.sms).toBe(true);
  });
});
