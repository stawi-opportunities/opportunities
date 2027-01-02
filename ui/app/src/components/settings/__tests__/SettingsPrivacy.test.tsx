import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as profile from '@/api/profile';
import * as email from '@/api/emailInsights';
import type { EmailStatus } from '@/api/emailInsights';
import type { StringKey } from '@/i18n/strings';
import { SettingsPrivacy } from '@/components/settings/SettingsPrivacy';
import { SettingsPage } from '@/components/settings/SettingsPage';

const logout = vi.fn();
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => ({ logout }) }));
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: vi.fn() }) }));
vi.mock('@/api/profile', async (orig) => {
  const real = await orig<typeof import('@/api/profile')>();
  return {
    ...real,
    deleteAccount: vi.fn(),
    exportMyData: vi.fn(),
    fetchEmployerDiscovery: vi.fn(() => new Promise(() => {})),
    fetchNotificationPrefs: vi.fn(() => new Promise(() => {})),
  };
});
vi.mock('@/api/emailInsights', () => ({
  fetchEmailStatus: vi.fn(),
  emailProblem: (e: unknown) => (e instanceof Error ? e.message : 'request failed'),
}));
vi.mock('@/api/hireStories', () => ({
  fetchHireStoryConsent: vi.fn(() => new Promise(() => {})),
  grantHireStoryConsent: vi.fn(),
  withdrawHireStoryConsent: vi.fn(),
}));

const t = (_k: string, fallback?: string) => fallback ?? _k;

function status(over: Partial<EmailStatus> = {}): EmailStatus {
  return {
    configured: true,
    consumer: 'stawi-cv',
    oauth_providers: [],
    connections: [],
    signals: [],
    suggested_count: 0,
    read_only_notice:
      'Stawi CV only reads mail you allow to detect application updates. It never sends or replies from your mailbox.',
    privacy_notice:
      'Your mailbox is private to you. Stawi Hire (employers) never gets access to your inbox or connected email.',
    ...over,
  };
}

function renderPrivacy(onManageEmail = vi.fn()) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <SettingsPrivacy t={t} onManageEmail={onManageEmail} />
    </QueryClientProvider>
  );
}

function apiError(status: number, title: string, detail: string) {
  return new Error(`API ${status}: ${JSON.stringify({ title, status, detail })}`);
}

const createObjectURL = vi.fn(() => 'blob:my-data');
const revokeObjectURL = vi.fn();

beforeEach(() => {
  logout.mockReset();
  logout.mockResolvedValue(undefined);
  vi.mocked(email.fetchEmailStatus).mockReset();
  vi.mocked(profile.deleteAccount).mockReset();
  vi.mocked(profile.exportMyData).mockReset();
  URL.createObjectURL = createObjectURL;
  URL.revokeObjectURL = revokeObjectURL;
});

afterEach(() => vi.restoreAllMocks());

describe('SettingsPrivacy: connected mailboxes and grants', () => {
  it('lists connected mailboxes and grants with safe metadata only', async () => {
    const connection = {
      id: 'conn-1',
      provider: 'imap',
      address: 'me@example.com',
      status: 'active',
      provider_scopes: ['imap.read'],
      backfill_window_days: 90,
      verified: true,
      last_sync_at: '2026-12-30T10:00:00Z',
      created_at: '2026-12-01T10:00:00Z',
      imap: {
        imap_host: 'imap.fastmail.com',
        imap_port: 993,
        imap_tls_mode: 'tls',
        username: 'me@example.com',
        smtp_configured: true,
      },
      grants: [
        {
          id: 'g1',
          connection_id: 'conn-1',
          consumer: 'stawi-cv',
          purpose: 'updates',
          scopes: ['mailbox.messages.read', 'mailbox.events.consume'],
          status: 'active',
          created_at: '2026-12-01T10:00:00Z',
        },
        {
          id: 'g2',
          connection_id: 'conn-1',
          consumer: 'old-consumer',
          purpose: 'legacy',
          scopes: ['mailbox.connections.read'],
          status: 'revoked',
          revoked_at: '2026-12-20T10:00:00Z',
        },
      ],
      // The backend never sends these, but the view must stay safe if it did.
      password: 'app-password-secret',
      access_token: 'provider-token-secret',
      body: 'full email body secret',
    };
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(
      status({ connections: [connection as unknown as EmailStatus['connections'][number]] })
    );
    renderPrivacy();

    const item = await screen.findByTestId('data-controls-mailbox-conn-1');
    expect(within(item).getByText('me@example.com')).toBeInTheDocument();
    expect(within(item).getByText(/IMAP \/ SMTP · Verified/)).toBeInTheDocument();
    expect(within(item).getByText('Connected')).toBeInTheDocument();
    expect(within(item).getByText(/imap\.fastmail\.com:993 \(tls\)/)).toBeInTheDocument();
    expect(within(item).getByText(/imap\.read/)).toBeInTheDocument();
    expect(within(item).getByText('90 days')).toBeInTheDocument();
    expect(within(item).getByText(/stawi-cv · updates/)).toBeInTheDocument();
    expect(
      within(item).getByText(/mailbox\.messages\.read, mailbox\.events\.consume/)
    ).toBeInTheDocument();
    expect(within(item).getByText(/Status: Active/)).toBeInTheDocument();
    expect(within(item).getByText(/old-consumer · legacy/)).toBeInTheDocument();
    expect(within(item).getByText(/Status: Revoked/)).toBeInTheDocument();

    expect(screen.queryByText(/app-password-secret/)).toBeNull();
    expect(screen.queryByText(/provider-token-secret/)).toBeNull();
    expect(screen.queryByText(/full email body secret/)).toBeNull();
  });

  it('shows when connected email is not enabled on the deployment', async () => {
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(status({ configured: false }));
    renderPrivacy();

    expect(await screen.findByText(/not enabled on this deployment yet/i)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Manage in Email settings' })).toBeNull();
  });

  it('shows an empty state and lets the seeker manage connected email', async () => {
    const onManageEmail = vi.fn();
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(status());
    renderPrivacy(onManageEmail);

    expect(await screen.findByText(/No connected mailboxes/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Manage in Email settings' }));
    expect(onManageEmail).toHaveBeenCalledTimes(1);
  });

  it('shows an error the seeker can act on when email status fails', async () => {
    vi.mocked(email.fetchEmailStatus).mockRejectedValue(new Error('network down'));
    renderPrivacy();

    expect(await screen.findByRole('alert', {}, { timeout: 4_000 })).toHaveTextContent(
      /could not load your connected mailboxes/i
    );
  });
});

describe('SettingsPrivacy: download my data', () => {
  beforeEach(() => {
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(status({ configured: false }));
  });

  it('downloads the data as a JSON file and says so', async () => {
    vi.mocked(profile.exportMyData).mockResolvedValue({
      exported_at: '2026-12-09T10:00:00Z',
      profile: { name: 'Amina' },
      mailbox: {
        connections: [{ id: 'c1', address: 'me@example.com' }],
        grants: [],
      },
    });
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Download my data' }));

    expect(await screen.findByRole('status')).toHaveTextContent('stawi-cv-my-data-2026-12-09.json');
    expect(click).toHaveBeenCalledTimes(1);
    const blob = (createObjectURL.mock.calls[0] as unknown as [Blob])[0];
    expect(blob.type).toBe('application/json');
    expect(await blob.text()).toContain('"name": "Amina"');
  });

  it('shows an error the user can act on when the download fails', async () => {
    vi.mocked(profile.exportMyData).mockRejectedValue(new Error('NETWORK_ERROR'));
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Download my data' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/could not download your data/i);
    expect(screen.getByRole('button', { name: 'Download my data' })).toBeEnabled();
  });
});

describe('SettingsPrivacy: delete account', () => {
  beforeEach(() => {
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(status({ configured: false }));
  });

  it('asks first, saying plainly what goes and what stays', async () => {
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));

    const confirm = screen.getByRole('region', { name: 'Delete your account?' });
    expect(within(confirm).getByText(/saved jobs/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/connected mailbox credentials/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/work photos/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/Applicant deleted their account/)).toBeInTheDocument();
    expect(within(confirm).getByText(/sign-in account/i)).toBeInTheDocument();
    expect(within(confirm).getByText(/cannot be undone/i)).toBeInTheDocument();
    expect(profile.deleteAccount).not.toHaveBeenCalled();

    fireEvent.click(within(confirm).getByRole('button', { name: 'Keep my account' }));
    expect(screen.queryByRole('region', { name: 'Delete your account?' })).toBeNull();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Delete my account' })).toHaveFocus()
    );
  });

  it('deletes, then signs the user out', async () => {
    vi.mocked(profile.deleteAccount).mockResolvedValue({ deleted: true, removed: {}, kept: [] });
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('status')).toHaveTextContent(/account is deleted/i);
    await waitFor(() => expect(logout).toHaveBeenCalledTimes(1));
    expect(profile.deleteAccount).toHaveBeenCalledTimes(1);
  });

  it('explains a plan that still renews and links to the plan settings', async () => {
    vi.mocked(profile.deleteAccount).mockRejectedValue(
      apiError(
        409,
        'plan_renews',
        'Your plan still renews every month. Cancel it in Settings, Subscription first, then delete your account.'
      )
    );
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/still renews every month/);
    expect(within(alert).getByRole('link', { name: /Go to your plan/ })).toHaveAttribute(
      'href',
      '#billing'
    );
    expect(logout).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Yes, delete everything' })).toBeEnabled();
  });

  it('asks the user to try again when the delete fails', async () => {
    vi.mocked(profile.deleteAccount).mockRejectedValue(apiError(502, 'delete_failed', 'x'));
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/could not delete your account/i);
    expect(logout).not.toHaveBeenCalled();
  });

  it('says nothing was deleted when mailbox data could not be removed', async () => {
    vi.mocked(profile.deleteAccount).mockRejectedValue(
      apiError(
        503,
        'mailbox_unavailable',
        'We could not disconnect and remove your connected mailbox data just now, so nothing was deleted. Please try again in a few minutes.'
      )
    );
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/connected mailbox data/i);
    expect(logout).not.toHaveBeenCalled();
  });

  it('says nothing was deleted when the employer applications could not be removed', async () => {
    vi.mocked(profile.deleteAccount).mockRejectedValue(
      apiError(
        503,
        'employer_applications_unavailable',
        'We could not remove your applications to employers just now, so nothing was deleted. Please try again in a few minutes.'
      )
    );
    renderPrivacy();

    fireEvent.click(screen.getByRole('button', { name: 'Delete my account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Yes, delete everything' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(/nothing was deleted/);
    expect(logout).not.toHaveBeenCalled();
  });
});

describe('SettingsPage privacy tab', () => {
  beforeEach(() => {
    vi.mocked(email.fetchEmailStatus).mockResolvedValue(status());
  });

  it('shows Privacy & data from Settings and opens it from Account', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const t = (k: StringKey, fallback?: string) => {
      if (k === 'settings.sectionPrivacy') return 'Privacy & data';
      if (k === 'settings.sectionAccount') return 'Account';
      if (k === 'settings.sectionNotifications') return 'Notifications';
      return fallback ?? k;
    };
    render(
      <QueryClientProvider client={client}>
        <SettingsPage t={t} />
      </QueryClientProvider>
    );

    fireEvent.click(screen.getByRole('tab', { name: 'Privacy & data' }));
    expect(await screen.findByText(/No connected mailboxes/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Download my data' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Delete my account' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('tab', { name: 'Account' }));
    fireEvent.click(screen.getByRole('button', { name: 'Open Privacy & data' }));
    expect(screen.getByRole('button', { name: 'Download my data' })).toBeInTheDocument();
  });
});
