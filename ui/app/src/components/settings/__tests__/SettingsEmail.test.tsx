import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as api from '@/api/emailInsights';
import type { EmailStatus } from '@/api/emailInsights';
import { SettingsEmail } from '@/components/settings/SettingsEmail';
import { SettingsPage } from '@/components/settings/SettingsPage';

const toast = vi.fn();
vi.mock('@/hooks/useToast', () => ({ useToast: () => ({ push: toast }) }));
vi.mock('@/api/emailInsights', () => ({
  fetchEmailStatus: vi.fn(),
  connectImap: vi.fn(),
  startEmailOAuth: vi.fn(),
  updateImapCredentials: vi.fn(),
  pauseConnection: vi.fn(),
  resumeConnection: vi.fn(),
  disconnectConnection: vi.fn(),
  revokeEmailGrant: vi.fn(),
  confirmSignal: vi.fn(),
  correctSignal: vi.fn(),
  ignoreSignal: vi.fn(),
  emailProblem: (e: unknown) => (e instanceof Error ? e.message : 'request failed'),
}));
vi.mock('@/api/preferences', () => ({ fetchPreferences: vi.fn(() => new Promise(() => {})) }));
vi.mock('@/api/profile', () => ({
  fetchNotificationPrefs: vi.fn(() => new Promise(() => {})),
  updateNotificationPrefs: vi.fn(),
}));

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

function renderEmail(client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={client}>
      <SettingsEmail />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  toast.mockReset();
  for (const fn of Object.values(api)) {
    if (typeof fn === 'function' && 'mockReset' in fn) (fn as ReturnType<typeof vi.fn>).mockReset();
  }
});

describe('SettingsEmail', () => {
  it('shows when connected email is not enabled on the deployment', async () => {
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(status({ configured: false }));
    renderEmail();
    expect(await screen.findByText(/not enabled on this deployment yet/i)).toBeInTheDocument();
    expect(screen.queryByText('Connect a mailbox')).not.toBeInTheDocument();
  });

  it('connects an IMAP/SMTP mailbox with an app password', async () => {
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(status());
    vi.mocked(api.connectImap).mockResolvedValue({
      connection: {
        id: 'c1',
        provider: 'imap',
        address: 'me@example.com',
        status: 'active',
        provider_scopes: ['imap.read'],
        backfill_window_days: 90,
        verified: true,
        grants: [],
      },
    });
    renderEmail();

    expect(await screen.findByText(/private to you/i)).toBeInTheDocument();
    expect(
      await screen.findByRole('form', { name: 'Connect email with app password' })
    ).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Continue with Gmail/i })).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('Email address'), {
      target: { value: 'me@example.com' },
    });
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'app-password' } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect mailbox' }));

    await waitFor(() =>
      expect(api.connectImap).toHaveBeenCalledWith(
        expect.objectContaining({
          imap_host: 'imap.fastmail.com',
          imap_tls_mode: 'tls',
          username: 'me@example.com',
          email_address: 'me@example.com',
          password: 'app-password',
        })
      )
    );
    await waitFor(() =>
      expect(toast).toHaveBeenCalledWith(expect.stringContaining('Mailbox connected'), 'success')
    );
  });

  it('requires an app password before submitting', async () => {
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(status());
    renderEmail();
    fireEvent.change(await screen.findByLabelText('Email address'), {
      target: { value: 'me@example.com' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Connect mailbox' }));
    expect(await screen.findByRole('alert')).toHaveTextContent(/app-specific password/i);
    expect(api.connectImap).not.toHaveBeenCalled();
  });

  it('offers configured OAuth providers and manages a connected mailbox', async () => {
    const conn = {
      id: 'conn-1',
      provider: 'imap',
      address: 'me@example.com',
      status: 'active',
      provider_scopes: ['imap.read'],
      backfill_window_days: 90,
      verified: true,
      last_sync_at: '2026-12-30T10:00:00Z',
      imap: {
        imap_host: 'imap.fastmail.com',
        imap_port: 993,
        imap_tls_mode: 'tls',
        username: 'me@example.com',
      },
      grants: [
        {
          id: 'g1',
          connection_id: 'conn-1',
          consumer: 'stawi-cv',
          purpose: 'updates',
          scopes: ['mailbox.messages.read'],
          status: 'active',
        },
      ],
    };
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(
      status({ oauth_providers: ['gmail'], connections: [conn] })
    );
    vi.mocked(api.pauseConnection).mockResolvedValue({ connection: { ...conn, status: 'paused' } });
    vi.mocked(api.disconnectConnection).mockResolvedValue({
      connection: { ...conn, status: 'revoked' },
    });
    renderEmail();

    expect(await screen.findByRole('button', { name: 'Continue with Gmail' })).toBeInTheDocument();
    expect(screen.getByText(/Stawi CV has read-only access/i)).toBeInTheDocument();
    expect(screen.getByText(/imap.fastmail.com:993 \(tls\)/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Pause checking' }));
    await waitFor(() => expect(api.pauseConnection).toHaveBeenCalledWith('conn-1'));

    fireEvent.click(screen.getByRole('button', { name: 'Disconnect mailbox' }));
    expect(await screen.findByText(/Disconnect me@example.com\?/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Yes, disconnect' }));
    await waitFor(() => expect(api.disconnectConnection).toHaveBeenCalledWith('conn-1'));
  });

  it('confirms or ignores application updates detected from email', async () => {
    const signals = [
      {
        id: 'sig-1',
        connection_id: 'conn-1',
        mailbox_message_id: 'm1',
        signal_kind: 'interview_invite',
        confidence: 0.75,
        stage_suggestion: 'interview',
        employer: 'Acme Ltd',
        role: 'Backend Engineer',
        application_id: 'app-1',
        opportunity_id: 'opp-1',
        sender: 'jobs@acme.test',
        sender_verified: true,
        received_at: '2026-12-30T10:00:00Z',
        excerpt: 'We would like to invite you to an interview',
        status: 'suggested',
      },
      {
        id: 'sig-2',
        connection_id: 'conn-1',
        mailbox_message_id: 'm2',
        signal_kind: 'rejection',
        confidence: 0.7,
        stage_suggestion: 'rejected',
        employer: 'Beta Corp',
        role: 'Analyst',
        sender: 'no-reply@lever.co',
        sender_verified: true,
        received_at: '2026-12-29T10:00:00Z',
        excerpt: 'We will not be moving forward',
        status: 'suggested',
      },
    ];
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(status({ signals, suggested_count: 2 }));
    vi.mocked(api.confirmSignal).mockResolvedValue({
      signal: { ...signals[0]!, status: 'confirmed' },
    });
    vi.mocked(api.ignoreSignal).mockResolvedValue({
      signal: { ...signals[1]!, status: 'ignored' },
    });
    renderEmail();

    expect(
      await screen.findByText('Application updates from email (2 to review)')
    ).toBeInTheDocument();
    expect(screen.getByText('Interview invitation')).toBeInTheDocument();
    expect(screen.getByText('Not selected')).toBeInTheDocument();
    expect(screen.getAllByText(/Recognised recruiting domain/)).toHaveLength(2);

    fireEvent.click(screen.getAllByRole('button', { name: 'Confirm update' })[0]!);
    await waitFor(() => expect(api.confirmSignal).toHaveBeenCalledWith('sig-1', 'interview'));

    fireEvent.click(screen.getAllByRole('button', { name: 'Not relevant' })[1]!);
    await waitFor(() => expect(api.ignoreSignal).toHaveBeenCalledWith('sig-2'));
  });

  it('routes a changed stage from the email prompt through the correction endpoint', async () => {
    const signal = {
      id: 'sig-correct',
      connection_id: 'conn-1',
      mailbox_message_id: 'm1',
      signal_kind: 'interview_invite',
      confidence: 0.75,
      stage_suggestion: 'interview',
      employer: 'Acme Ltd',
      role: 'Backend Engineer',
      application_id: 'app-1',
      sender: 'jobs@acme.test',
      sender_verified: true,
      received_at: '2026-12-30T10:00:00Z',
      excerpt: 'We would like to invite you to an interview',
      status: 'suggested',
    };
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(
      status({ signals: [signal], suggested_count: 1 })
    );
    vi.mocked(api.correctSignal).mockResolvedValue({
      signal: { ...signal, status: 'corrected' },
    });
    renderEmail();

    fireEvent.change(await screen.findByLabelText('Stage for sig-correct'), {
      target: { value: 'offer' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm update' }));
    await waitFor(() => expect(api.correctSignal).toHaveBeenCalledWith('sig-correct', 'offer'));
    expect(api.confirmSignal).not.toHaveBeenCalled();
  });

  it('has an Email tab on Settings', async () => {
    vi.mocked(api.fetchEmailStatus).mockResolvedValue(status());
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <SettingsPage t={(k, f) => (k === 'settings.sectionEmail' ? 'Email' : (f ?? k))} />
      </QueryClientProvider>
    );
    fireEvent.click(screen.getByRole('tab', { name: 'Email' }));
    expect(await screen.findByText('Connect a mailbox')).toBeInTheDocument();
  });
});
