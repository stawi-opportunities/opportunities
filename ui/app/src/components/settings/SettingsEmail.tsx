import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Panel } from '@/components/dashboard/Panel';
import { Button } from '@/components/ui/Button';
import { useToast } from '@/hooks/useToast';
import {
  confirmSignal,
  connectImap,
  correctSignal,
  disconnectConnection,
  emailProblem,
  fetchEmailStatus,
  ignoreSignal,
  pauseConnection,
  resumeConnection,
  revokeEmailGrant,
  startEmailOAuth,
  updateImapCredentials,
  type EmailConnection,
  type EmailSignal,
  type ImapConnectInput,
} from '@/api/emailInsights';

const STAGE_OPTIONS = [
  { value: '', label: 'Use suggested stage' },
  { value: 'applied', label: 'Applied' },
  { value: 'responded', label: 'They replied' },
  { value: 'interview', label: 'Interview' },
  { value: 'offer', label: 'Offer' },
  { value: 'hired', label: 'Got the job' },
  { value: 'rejected', label: 'Not chosen' },
];

const KIND_LABELS: Record<string, string> = {
  acknowledgement: 'Application received',
  screening: 'Screening / response',
  info_request: 'More information requested',
  assessment: 'Assessment / task',
  interview_invite: 'Interview invitation',
  interview_change: 'Interview changed',
  interview_cancel: 'Interview cancelled',
  offer: 'Offer',
  rejection: 'Not selected',
  recruiter_reply: 'Recruiter reply',
  unrelated: 'Unrelated',
};

const STATUS_LABELS: Record<string, string> = {
  suggested: 'Needs your review',
  confirmed: 'Confirmed',
  corrected: 'Corrected',
  ignored: 'Ignored',
  superseded: 'Superseded',
};

interface Preset {
  id: string;
  label: string;
  imapHost: string;
  imapPort: number;
  imapTls: string;
}

const PRESETS: Preset[] = [
  {
    id: 'custom',
    label: 'Custom / self-hosted IMAP server',
    imapHost: '',
    imapPort: 993,
    imapTls: 'tls',
  },
  {
    id: 'fastmail',
    label: 'Fastmail',
    imapHost: 'imap.fastmail.com',
    imapPort: 993,
    imapTls: 'tls',
  },
  {
    id: 'icloud',
    label: 'iCloud Mail',
    imapHost: 'imap.mail.me.com',
    imapPort: 993,
    imapTls: 'tls',
  },
  {
    id: 'yahoo',
    label: 'Yahoo Mail',
    imapHost: 'imap.mail.yahoo.com',
    imapPort: 993,
    imapTls: 'tls',
  },
  { id: 'zoho', label: 'Zoho Mail', imapHost: 'imap.zoho.com', imapPort: 993, imapTls: 'tls' },
];

function providerLabel(provider: string): string {
  if (provider === 'imap') return 'IMAP / SMTP';
  if (provider === 'gmail') return 'Gmail';
  if (provider === 'microsoft') return 'Microsoft Outlook';
  return provider;
}

function connectionStatusLabel(status: string): string {
  switch (status) {
    case 'active':
      return 'Connected';
    case 'paused':
      return 'Paused';
    case 'error':
      return 'Needs attention';
    case 'pending':
      return 'Pending';
    case 'revoked':
      return 'Disconnected';
    default:
      return status;
  }
}

function lastErrorLabel(code?: string): string {
  switch (code) {
    case 'provider_auth_rejected':
      return 'The mail server rejected the saved sign-in. Update the app password to reconnect.';
    case 'provider_sync_failed':
      return 'The last mailbox check failed; Stawi CV will retry.';
    default:
      return code ? 'The last mailbox check reported an error.' : '';
  }
}

function signalKindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind.replaceAll('_', ' ');
}

function formatDate(value?: string): string {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

function buildConnectPayload(form: ConnectForm): ImapConnectInput {
  const payload: ImapConnectInput = {
    imap_host: form.imapHost.trim(),
    imap_port: Number(form.imapPort) || 0,
    imap_tls_mode: form.imapTls,
    username: form.username.trim() || form.email.trim(),
    password: form.password,
    email_address: form.email.trim(),
  };
  if (form.smtpHost.trim()) {
    payload.smtp_host = form.smtpHost.trim();
    payload.smtp_port = Number(form.smtpPort) || 0;
    payload.smtp_tls_mode = form.smtpTls;
    if (form.smtpUsername.trim()) payload.smtp_username = form.smtpUsername.trim();
    if (form.smtpPassword) payload.smtp_password = form.smtpPassword;
  }
  return payload;
}

interface ConnectForm {
  preset: string;
  email: string;
  username: string;
  password: string;
  imapHost: string;
  imapPort: string;
  imapTls: string;
  smtpHost: string;
  smtpPort: string;
  smtpTls: string;
  smtpUsername: string;
  smtpPassword: string;
}

const EMPTY_CONNECT_FORM: ConnectForm = {
  preset: 'fastmail',
  email: '',
  username: '',
  password: '',
  imapHost: 'imap.fastmail.com',
  imapPort: '993',
  imapTls: 'tls',
  smtpHost: '',
  smtpPort: '',
  smtpTls: 'starttls',
  smtpUsername: '',
  smtpPassword: '',
};

export function SettingsEmail() {
  const { push } = useToast();
  const queryClient = useQueryClient();
  const [form, setForm] = useState<ConnectForm>(EMPTY_CONNECT_FORM);
  const [formError, setFormError] = useState('');
  const statusQuery = useQuery({
    queryKey: ['me', 'email'],
    queryFn: fetchEmailStatus,
    staleTime: 30_000,
    retry: 1,
  });
  const status = statusQuery.data;

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const params = new URLSearchParams(window.location.search);
    if (params.get('email') === 'connected') {
      push(
        'Email connected. Stawi CV will look for application updates from your inbox.',
        'success'
      );
      params.delete('email');
      params.delete('mailbox_status');
      params.delete('connection_id');
      params.delete('grant_id');
      params.delete('mailbox_consumer');
      const query = params.toString();
      const url = new URL(window.location.href);
      url.search = query ? `?${query}` : '';
      window.history.replaceState(window.history.state, '', url.toString());
    }
  }, [push]);

  const refresh = () => queryClient.invalidateQueries({ queryKey: ['me', 'email'] });

  const connectMutation = useMutation({
    mutationFn: (input: ImapConnectInput) => connectImap(input),
    onSuccess: async () => {
      setForm({
        ...EMPTY_CONNECT_FORM,
        preset: form.preset,
        imapHost: form.imapHost,
        imapPort: form.imapPort,
        imapTls: form.imapTls,
      });
      setFormError('');
      push(
        'Mailbox connected. Stawi CV will look for application updates in your inbox.',
        'success'
      );
      await refresh();
    },
    onError: (err) => {
      const message = emailProblem(err);
      setFormError(message);
      push(message, 'error');
    },
  });

  const oauthMutation = useMutation({
    mutationFn: (provider: 'gmail' | 'microsoft') => startEmailOAuth(provider),
    onSuccess: (res) => {
      if (res.authorization_url) window.location.assign(res.authorization_url);
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });

  const suggestedCount = status?.suggested_count ?? 0;
  const connections = status?.connections ?? [];
  const signals = status?.signals ?? [];

  const oauthButtons = useMemo(() => {
    const providers = status?.oauth_providers ?? [];
    return providers.map((p) => ({
      id: p,
      label:
        p === 'gmail'
          ? 'Continue with Gmail'
          : p === 'microsoft'
            ? 'Continue with Outlook'
            : `Continue with ${p}`,
    }));
  }, [status?.oauth_providers]);

  function updateForm<K extends keyof ConnectForm>(key: K, value: ConnectForm[K]) {
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  function choosePreset(id: string) {
    const preset = PRESETS.find((p) => p.id === id) ?? PRESETS[0]!;
    setForm((prev) => ({
      ...prev,
      preset: preset.id,
      imapHost: preset.imapHost,
      imapPort: String(preset.imapPort),
      imapTls: preset.imapTls,
    }));
  }

  return (
    <div className="space-y-6">
      <Panel title="Connected email">
        <p className="text-sm text-secondary">
          {status?.privacy_notice ??
            'Your mailbox is private to you. Stawi Hire (employers) never gets access to your inbox or connected email.'}
        </p>
        <p className="mt-2 text-sm text-secondary">
          {status?.read_only_notice ??
            'Stawi CV only reads mail you allow to detect application updates. It never sends or replies from your mailbox.'}
        </p>
        {statusQuery.isError && (
          <p role="alert" className="callout-danger mt-4">
            We could not load your connected email settings just now. Check your connection and try
            again.
          </p>
        )}
        {statusQuery.isLoading && (
          <p className="mt-4 text-sm text-secondary">Loading your email settings…</p>
        )}
        {status && !status.configured && (
          <p
            role="status"
            className="mt-4 rounded-md border border-muted bg-surface-muted px-3 py-2 text-sm"
          >
            Connected email is not enabled on this deployment yet.
          </p>
        )}
      </Panel>

      {status?.configured && (
        <Panel title="Connect a mailbox">
          {(oauthButtons.length > 0 || connections.length === 0) && (
            <div className="space-y-4">
              {oauthButtons.length > 0 && (
                <div>
                  <p className="text-sm font-medium text-main">Sign in with your mail provider</p>
                  <p className="mt-1 text-xs text-secondary">
                    You will approve read-only access on your provider&apos;s page. Stawi CV never
                    receives your provider password or tokens.
                  </p>
                  <div className="mt-3 flex flex-wrap gap-3">
                    {oauthButtons.map((p) => (
                      <Button
                        key={p.id}
                        variant="secondary"
                        loading={oauthMutation.isPending && oauthMutation.variables === p.id}
                        onClick={() => oauthMutation.mutate(p.id as 'gmail' | 'microsoft')}
                      >
                        {p.label}
                      </Button>
                    ))}
                  </div>
                </div>
              )}

              <form
                aria-label="Connect email with app password"
                className="space-y-4 rounded-lg border border-muted p-4"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!form.email.trim()) {
                    setFormError('Enter the email address you want to connect.');
                    return;
                  }
                  if (!form.password) {
                    setFormError('Enter the app-specific password from your mail provider.');
                    return;
                  }
                  if (!form.imapHost.trim()) {
                    setFormError('Enter the IMAP server address.');
                    return;
                  }
                  setFormError('');
                  connectMutation.mutate(buildConnectPayload(form));
                }}
              >
                <div>
                  <h3 className="text-base font-semibold text-main">Use an email app password</h3>
                  <p className="mt-1 text-xs text-secondary">
                    Works with Fastmail, iCloud, Yahoo, Zoho, and work or self-hosted mail servers.
                    Use an app-specific password, never your main account password. The password is
                    verified by the shared Mailbox Service, stored encrypted, and never returned to
                    Stawi CV or your browser.
                  </p>
                </div>

                <div className="grid gap-3 sm:grid-cols-2">
                  <label className="block text-sm">
                    <span className="font-medium text-main">Mail provider</span>
                    <select
                      aria-label="Mail provider preset"
                      className="input mt-1 w-full"
                      value={form.preset}
                      onChange={(e) => choosePreset(e.target.value)}
                    >
                      {PRESETS.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.label}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label className="block text-sm">
                    <span className="font-medium text-main">Email address</span>
                    <input
                      aria-label="Email address"
                      type="email"
                      autoComplete="email"
                      className="input mt-1 w-full"
                      placeholder="you@example.com"
                      value={form.email}
                      onChange={(e) => updateForm('email', e.target.value)}
                    />
                  </label>
                  <label className="block text-sm">
                    <span className="font-medium text-main">App-specific password</span>
                    <input
                      aria-label="App password"
                      type="password"
                      autoComplete="new-password"
                      className="input mt-1 w-full"
                      value={form.password}
                      onChange={(e) => updateForm('password', e.target.value)}
                    />
                  </label>
                  <label className="block text-sm">
                    <span className="font-medium text-main">Username (optional)</span>
                    <input
                      aria-label="Mail username"
                      type="text"
                      autoComplete="username"
                      className="input mt-1 w-full"
                      placeholder="Usually your email address"
                      value={form.username}
                      onChange={(e) => updateForm('username', e.target.value)}
                    />
                  </label>
                  <label className="block text-sm">
                    <span className="font-medium text-main">IMAP server</span>
                    <input
                      aria-label="IMAP host"
                      type="text"
                      className="input mt-1 w-full"
                      placeholder="imap.example.com"
                      value={form.imapHost}
                      onChange={(e) => updateForm('imapHost', e.target.value)}
                    />
                  </label>
                  <div className="grid grid-cols-2 gap-2">
                    <label className="block text-sm">
                      <span className="font-medium text-main">Port</span>
                      <input
                        aria-label="IMAP port"
                        type="number"
                        min="1"
                        max="65535"
                        className="input mt-1 w-full"
                        value={form.imapPort}
                        onChange={(e) => updateForm('imapPort', e.target.value)}
                      />
                    </label>
                    <label className="block text-sm">
                      <span className="font-medium text-main">Security</span>
                      <select
                        aria-label="IMAP TLS mode"
                        className="input mt-1 w-full"
                        value={form.imapTls}
                        onChange={(e) => updateForm('imapTls', e.target.value)}
                      >
                        <option value="tls">TLS (993)</option>
                        <option value="starttls">STARTTLS (143)</option>
                      </select>
                    </label>
                  </div>
                </div>

                <details className="rounded-md border border-muted p-3">
                  <summary className="cursor-pointer text-sm font-medium text-main">
                    Optional SMTP details (validated now, not used to send)
                  </summary>
                  <p className="mt-2 text-xs text-secondary">
                    Stawi CV never sends or replies from your mailbox. SMTP details are optional and
                    only checked so a future, explicitly approved send capability can reuse the
                    connection.
                  </p>
                  <div className="mt-3 grid gap-3 sm:grid-cols-2">
                    <label className="block text-sm">
                      <span className="font-medium text-main">SMTP server</span>
                      <input
                        aria-label="SMTP host"
                        type="text"
                        className="input mt-1 w-full"
                        placeholder="smtp.example.com"
                        value={form.smtpHost}
                        onChange={(e) => updateForm('smtpHost', e.target.value)}
                      />
                    </label>
                    <div className="grid grid-cols-2 gap-2">
                      <label className="block text-sm">
                        <span className="font-medium text-main">Port</span>
                        <input
                          aria-label="SMTP port"
                          type="number"
                          min="1"
                          max="65535"
                          className="input mt-1 w-full"
                          value={form.smtpPort}
                          onChange={(e) => updateForm('smtpPort', e.target.value)}
                        />
                      </label>
                      <label className="block text-sm">
                        <span className="font-medium text-main">Security</span>
                        <select
                          aria-label="SMTP TLS mode"
                          className="input mt-1 w-full"
                          value={form.smtpTls}
                          onChange={(e) => updateForm('smtpTls', e.target.value)}
                        >
                          <option value="starttls">STARTTLS (587)</option>
                          <option value="tls">TLS (465)</option>
                        </select>
                      </label>
                    </div>
                    <label className="block text-sm">
                      <span className="font-medium text-main">SMTP username (optional)</span>
                      <input
                        aria-label="SMTP username"
                        type="text"
                        className="input mt-1 w-full"
                        value={form.smtpUsername}
                        onChange={(e) => updateForm('smtpUsername', e.target.value)}
                      />
                    </label>
                    <label className="block text-sm">
                      <span className="font-medium text-main">SMTP password (optional)</span>
                      <input
                        aria-label="SMTP password"
                        type="password"
                        autoComplete="new-password"
                        className="input mt-1 w-full"
                        value={form.smtpPassword}
                        onChange={(e) => updateForm('smtpPassword', e.target.value)}
                      />
                    </label>
                  </div>
                </details>

                {formError && (
                  <p role="alert" className="callout-danger">
                    {formError}
                  </p>
                )}
                <Button type="submit" loading={connectMutation.isPending}>
                  Connect mailbox
                </Button>
              </form>
            </div>
          )}
        </Panel>
      )}

      {connections.length > 0 && (
        <Panel title="Your connected mailboxes">
          <ul className="space-y-4">
            {connections.map((conn) => (
              <ConnectionCard key={conn.id} connection={conn} onChanged={refresh} />
            ))}
          </ul>
        </Panel>
      )}

      <Panel
        title={`Application updates from email${suggestedCount > 0 ? ` (${suggestedCount} to review)` : ''}`}
      >
        <p className="text-sm text-secondary">
          Stawi CV reads only application-related updates you allow and suggests changes for you to
          confirm. Nothing is applied silently when it is uncertain, and emails are never sent
          automatically.
        </p>
        {signals.length === 0 ? (
          <p className="mt-4 text-sm text-secondary">
            No application updates found yet. After connecting a mailbox, new employer replies and
            interview invitations will appear here for review.
          </p>
        ) : (
          <ul className="mt-4 space-y-3">
            {signals.map((sig) => (
              <SignalRow key={sig.id} signal={sig} onChanged={refresh} />
            ))}
          </ul>
        )}
      </Panel>
    </div>
  );
}

function ConnectionCard({
  connection,
  onChanged,
}: {
  connection: EmailConnection;
  onChanged: () => Promise<unknown>;
}) {
  const { push } = useToast();
  const [confirming, setConfirming] = useState<'' | 'disconnect' | 'grant'>('');
  const [editing, setEditing] = useState(false);
  const [password, setPassword] = useState('');
  const [host, setHost] = useState(connection.imap?.imap_host ?? '');
  const [port, setPort] = useState(String(connection.imap?.imap_port ?? ''));
  const [tlsMode, setTlsMode] = useState(connection.imap?.imap_tls_mode ?? 'tls');
  const [username, setUsername] = useState(connection.imap?.username ?? '');
  const [emailAddress, setEmailAddress] = useState(connection.address);
  const [rotateError, setRotateError] = useState('');

  useEffect(() => {
    if (connection.imap) {
      setHost(connection.imap.imap_host);
      setPort(String(connection.imap.imap_port));
      setTlsMode(connection.imap.imap_tls_mode);
      setUsername(connection.imap.username);
      setEmailAddress(connection.address);
    }
  }, [connection.id, connection.address, connection.imap]);

  const pauseMutation = useMutation({
    mutationFn: () => pauseConnection(connection.id),
    onSuccess: async () => {
      push('Mailbox paused. Stawi CV will stop reading until you resume.', 'success');
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });
  const resumeMutation = useMutation({
    mutationFn: () => resumeConnection(connection.id),
    onSuccess: async () => {
      push('Mailbox resumed.', 'success');
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });
  const disconnectMutation = useMutation({
    mutationFn: () => disconnectConnection(connection.id),
    onSuccess: async () => {
      setConfirming('');
      push('Mailbox disconnected and its stored credentials removed.', 'success');
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });
  const rotateMutation = useMutation({
    mutationFn: () =>
      updateImapCredentials(connection.id, {
        imap_host: host.trim(),
        imap_port: Number(port) || 0,
        imap_tls_mode: tlsMode,
        username: username.trim(),
        email_address: emailAddress.trim(),
        ...(password ? { password } : {}),
      }),
    onSuccess: async () => {
      setPassword('');
      setEditing(false);
      setRotateError('');
      push('Mailbox credentials updated and verified.', 'success');
      await onChanged();
    },
    onError: (err) => {
      const msg = emailProblem(err);
      setRotateError(msg);
      push(msg, 'error');
    },
  });
  const revokeGrantMutation = useMutation({
    mutationFn: (grantId: string) => revokeEmailGrant(grantId),
    onSuccess: async () => {
      setConfirming('');
      push('Stawi CV access to this mailbox revoked.', 'success');
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });

  const activeGrants = connection.grants.filter((g) => g.status === 'active');
  const errorText = lastErrorLabel(connection.last_error_code);

  return (
    <li
      className="rounded-lg border border-muted p-4"
      data-testid={`email-connection-${connection.id}`}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="break-words font-semibold text-main">{connection.address}</p>
          <p className="text-xs text-secondary">
            {providerLabel(connection.provider)}
            {connection.verified ? ' · Verified' : ' · Not verified yet'}
            {connection.last_sync_at
              ? ` · Last checked ${formatDate(connection.last_sync_at)}`
              : ''}
          </p>
        </div>
        <span className="tag shrink-0">{connectionStatusLabel(connection.status)}</span>
      </div>

      {errorText && <p className="callout-danger mt-3 text-sm">{errorText}</p>}

      {connection.imap && (
        <p className="mt-2 text-xs text-secondary">
          Server: {connection.imap.imap_host}:{connection.imap.imap_port} (
          {connection.imap.imap_tls_mode}) · User: {connection.imap.username}
          {connection.imap.smtp_configured ? ' · SMTP details saved (not used to send)' : ''}
        </p>
      )}

      {activeGrants.length > 0 && (
        <div className="mt-3 rounded-md bg-surface-muted px-3 py-2 text-xs">
          <p className="font-medium text-main">Stawi CV has read-only access</p>
          <ul className="mt-1 space-y-1 text-secondary">
            {activeGrants.map((g) => (
              <li key={g.id}>
                {g.consumer}: {g.scopes.join(', ')}
              </li>
            ))}
          </ul>
        </div>
      )}

      <div className="mt-4 flex flex-wrap gap-2">
        {connection.status === 'active' && (
          <Button
            variant="secondary"
            size="sm"
            loading={pauseMutation.isPending}
            onClick={() => pauseMutation.mutate()}
          >
            Pause checking
          </Button>
        )}
        {(connection.status === 'paused' || connection.status === 'error') && (
          <Button
            variant="secondary"
            size="sm"
            loading={resumeMutation.isPending}
            onClick={() => resumeMutation.mutate()}
          >
            Resume checking
          </Button>
        )}
        {connection.imap && (
          <Button variant="secondary" size="sm" onClick={() => setEditing((v) => !v)}>
            {editing ? 'Close credentials' : 'Update password / server'}
          </Button>
        )}
        {activeGrants.length > 0 && (
          <Button
            variant="secondary"
            size="sm"
            onClick={() => setConfirming(confirming === 'grant' ? '' : 'grant')}
          >
            Revoke Stawi CV access
          </Button>
        )}
        <Button
          variant="secondary"
          size="sm"
          className="border-danger/40 text-danger-ink hover:border-danger"
          onClick={() => setConfirming(confirming === 'disconnect' ? '' : 'disconnect')}
        >
          Disconnect mailbox
        </Button>
      </div>

      {confirming === 'grant' && activeGrants[0] && (
        <div role="alert" className="mt-3 rounded-md border border-danger/30 p-3 text-sm">
          <p className="text-main">
            Revoke Stawi CV&apos;s access to this mailbox? The mailbox stays connected in the
            Mailbox Service; Stawi CV stops reading until you connect it again here.
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button
              variant="danger"
              size="sm"
              loading={revokeGrantMutation.isPending}
              onClick={() => revokeGrantMutation.mutate(activeGrants[0]!.id)}
            >
              Yes, revoke access
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setConfirming('')}>
              Cancel
            </Button>
          </div>
        </div>
      )}

      {confirming === 'disconnect' && (
        <div role="alert" className="mt-3 rounded-md border border-danger/30 p-3 text-sm">
          <p className="text-main">
            Disconnect {connection.address}? Stawi CV will remove the stored mailbox credentials,
            revoke its access, and stop reading email. You can reconnect later.
          </p>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button
              variant="danger"
              size="sm"
              loading={disconnectMutation.isPending}
              onClick={() => disconnectMutation.mutate()}
            >
              Yes, disconnect
            </Button>
            <Button variant="secondary" size="sm" onClick={() => setConfirming('')}>
              Cancel
            </Button>
          </div>
        </div>
      )}

      {editing && connection.imap && (
        <form
          aria-label="Update mailbox credentials"
          className="mt-4 space-y-3 rounded-md border border-muted p-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (!host.trim()) {
              setRotateError('IMAP server is required.');
              return;
            }
            setRotateError('');
            rotateMutation.mutate();
          }}
        >
          <p className="text-sm font-medium text-main">Update IMAP credentials</p>
          <p className="text-xs text-secondary">
            Leave the password blank to keep the saved app password. A new password is verified
            before replacing the saved one.
          </p>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="block text-sm">
              <span className="font-medium text-main">IMAP server</span>
              <input
                aria-label="Update IMAP host"
                className="input mt-1 w-full"
                value={host}
                onChange={(e) => setHost(e.target.value)}
              />
            </label>
            <div className="grid grid-cols-2 gap-2">
              <label className="block text-sm">
                <span className="font-medium text-main">Port</span>
                <input
                  aria-label="Update IMAP port"
                  type="number"
                  className="input mt-1 w-full"
                  value={port}
                  onChange={(e) => setPort(e.target.value)}
                />
              </label>
              <label className="block text-sm">
                <span className="font-medium text-main">Security</span>
                <select
                  aria-label="Update IMAP TLS mode"
                  className="input mt-1 w-full"
                  value={tlsMode}
                  onChange={(e) => setTlsMode(e.target.value)}
                >
                  <option value="tls">TLS</option>
                  <option value="starttls">STARTTLS</option>
                </select>
              </label>
            </div>
            <label className="block text-sm">
              <span className="font-medium text-main">Username</span>
              <input
                aria-label="Update username"
                className="input mt-1 w-full"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
              />
            </label>
            <label className="block text-sm">
              <span className="font-medium text-main">Email address</span>
              <input
                aria-label="Update email address"
                type="email"
                className="input mt-1 w-full"
                value={emailAddress}
                onChange={(e) => setEmailAddress(e.target.value)}
              />
            </label>
            <label className="block text-sm">
              <span className="font-medium text-main">New app password (optional)</span>
              <input
                aria-label="New app password"
                type="password"
                autoComplete="new-password"
                className="input mt-1 w-full"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
              />
            </label>
          </div>
          {rotateError && (
            <p role="alert" className="callout-danger">
              {rotateError}
            </p>
          )}
          <div className="flex flex-wrap gap-2">
            <Button type="submit" size="sm" loading={rotateMutation.isPending}>
              Save and verify
            </Button>
            <Button
              variant="secondary"
              size="sm"
              onClick={() => {
                setEditing(false);
                setPassword('');
                setRotateError('');
              }}
            >
              Cancel
            </Button>
          </div>
        </form>
      )}
    </li>
  );
}

function SignalRow({
  signal,
  onChanged,
}: {
  signal: EmailSignal;
  onChanged: () => Promise<unknown>;
}) {
  const { push } = useToast();
  const [stage, setStage] = useState(signal.stage_suggestion ?? '');
  const suggestion = signal.stage_suggestion ?? '';
  const isCorrection = stage !== '' && stage !== suggestion;
  const confirmMutation = useMutation({
    mutationFn: () =>
      isCorrection ? correctSignal(signal.id, stage) : confirmSignal(signal.id, stage || undefined),
    onSuccess: async () => {
      push(
        isCorrection ? 'Correction saved to your tracker.' : 'Application update confirmed.',
        'success'
      );
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });
  const ignoreMutation = useMutation({
    mutationFn: () => ignoreSignal(signal.id),
    onSuccess: async () => {
      push('Email update ignored.', 'success');
      await onChanged();
    },
    onError: (err) => push(emailProblem(err), 'error'),
  });
  const suggested = signal.status === 'suggested';

  return (
    <li className="rounded-lg border border-muted p-3" data-testid={`email-signal-${signal.id}`}>
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="font-semibold text-main">{signalKindLabel(signal.signal_kind)}</p>
          {(signal.employer || signal.role) && (
            <p className="text-sm text-secondary">
              {[signal.role, signal.employer].filter(Boolean).join(' · ')}
            </p>
          )}
        </div>
        <span className="tag shrink-0">{STATUS_LABELS[signal.status] ?? signal.status}</span>
      </div>
      {signal.excerpt && <p className="mt-2 text-sm text-main">“{signal.excerpt}”</p>}
      <p className="mt-2 text-xs text-secondary">
        From {signal.sender || 'unknown sender'}
        {signal.sender_verified ? ' · Recognised recruiting domain' : ''}
        {signal.received_at ? ` · ${formatDate(signal.received_at)}` : ''}
        {signal.deadline ? ` · Due ${formatDate(signal.deadline)}` : ''}
        {signal.event_time ? ` · Event ${formatDate(signal.event_time)}` : ''}
        {typeof signal.confidence === 'number'
          ? ` · ${Math.round(signal.confidence * 100)}% confidence`
          : ''}
      </p>
      {signal.location && (
        <p className="mt-1 text-xs text-secondary">Location: {signal.location}</p>
      )}
      {signal.meeting_link && (
        <p className="mt-1 text-xs">
          <a
            className="link"
            href={signal.meeting_link}
            target="_blank"
            rel="noopener noreferrer nofollow"
          >
            Open meeting link
          </a>
        </p>
      )}

      {suggested && (
        <div className="mt-3 flex flex-wrap items-end gap-2">
          {signal.application_id && (
            <label className="block text-xs">
              <span className="font-medium text-main">Move application to</span>
              <select
                aria-label={`Stage for ${signal.id}`}
                className="input mt-1"
                value={stage}
                onChange={(e) => setStage(e.target.value)}
              >
                {STAGE_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </label>
          )}
          <Button
            size="sm"
            loading={confirmMutation.isPending}
            onClick={() => confirmMutation.mutate()}
          >
            {signal.application_id ? 'Confirm update' : 'Looks relevant'}
          </Button>
          <Button
            variant="secondary"
            size="sm"
            loading={ignoreMutation.isPending}
            onClick={() => ignoreMutation.mutate()}
          >
            Not relevant
          </Button>
        </div>
      )}
    </li>
  );
}
