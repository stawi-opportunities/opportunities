import { useQuery } from '@tanstack/react-query';
import { fetchEmailStatus, type EmailConnection, type EmailGrant } from '@/api/emailInsights';
import { Panel } from '@/components/dashboard/Panel';
import { Button } from '@/components/ui/Button';
import type { StringKey } from '@/i18n/strings';
import { DeleteAccountPanel, ExportDataPanel } from './AccountDataPanels';
import { SettingsHireStories } from './SettingsHireStories';

function providerLabel(provider: string): string {
  if (provider === 'imap') return 'IMAP / SMTP';
  if (provider === 'gmail') return 'Gmail';
  if (provider === 'microsoft') return 'Microsoft Outlook';
  if (provider === 'forwarding') return 'Forwarding';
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

function grantStatusLabel(status: string): string {
  switch (status) {
    case 'active':
      return 'Active';
    case 'revoked':
      return 'Revoked';
    case 'expired':
      return 'Expired';
    default:
      return status;
  }
}

function lastErrorLabel(code?: string): string {
  switch (code) {
    case 'provider_auth_rejected':
      return 'The mail server rejected the saved sign-in. Update the app password in Email settings to reconnect.';
    case 'provider_sync_failed':
      return 'The last mailbox check failed; Stawi CV will retry.';
    default:
      return code ? 'The last mailbox check reported an error.' : '';
  }
}

function formatDate(value?: string): string {
  if (!value) return '';
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' });
}

function GrantSummary({ grant }: { grant: EmailGrant }) {
  return (
    <li
      className="rounded-md bg-surface-muted px-3 py-2 text-xs"
      data-testid={`access-grant-${grant.id}`}
    >
      <p className="font-medium text-main">
        {grant.consumer}
        {grant.purpose ? ` · ${grant.purpose}` : ''}
      </p>
      <p className="mt-1 text-secondary">
        Read access: {grant.scopes.length > 0 ? grant.scopes.join(', ') : 'no scopes reported'}
      </p>
      <p className="mt-1 text-secondary">
        Status: {grantStatusLabel(grant.status)}
        {grant.created_at ? ` · Granted ${formatDate(grant.created_at)}` : ''}
        {grant.revoked_at ? ` · Revoked ${formatDate(grant.revoked_at)}` : ''}
      </p>
    </li>
  );
}

function MailboxSummary({ connection }: { connection: EmailConnection }) {
  const errorText = lastErrorLabel(connection.last_error_code);
  return (
    <li
      className="rounded-lg border border-muted p-4"
      data-testid={`data-controls-mailbox-${connection.id}`}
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
            {connection.created_at ? ` · Connected ${formatDate(connection.created_at)}` : ''}
          </p>
        </div>
        <span className="tag shrink-0">{connectionStatusLabel(connection.status)}</span>
      </div>

      {errorText && <p className="callout-danger mt-3 text-sm">{errorText}</p>}

      <dl className="mt-3 grid gap-1 text-xs text-secondary">
        <div>
          <dt className="inline font-medium text-main">Provider scopes: </dt>
          <dd className="inline">
            {connection.provider_scopes.length > 0
              ? connection.provider_scopes.join(', ')
              : 'none reported'}
          </dd>
        </div>
        {connection.backfill_window_days > 0 && (
          <div>
            <dt className="inline font-medium text-main">Mailbox lookback: </dt>
            <dd className="inline">{connection.backfill_window_days} days</dd>
          </div>
        )}
        {connection.imap && (
          <div>
            <dt className="inline font-medium text-main">Mail server: </dt>
            <dd className="inline break-all">
              {connection.imap.imap_host}:{connection.imap.imap_port} (
              {connection.imap.imap_tls_mode}) · User {connection.imap.username}
              {connection.imap.smtp_configured ? ' · SMTP details saved (not used to send)' : ''}
            </dd>
          </div>
        )}
      </dl>

      <div className="mt-3">
        <p className="text-xs font-medium text-main">Access grants</p>
        {connection.grants.length === 0 ? (
          <p className="mt-1 text-xs text-secondary">No access grants for this mailbox.</p>
        ) : (
          <ul className="mt-2 space-y-2">
            {connection.grants.map((grant) => (
              <GrantSummary key={grant.id} grant={grant} />
            ))}
          </ul>
        )}
      </div>
    </li>
  );
}

/**
 * Data controls / Privacy: lists connected mailboxes and their access
 * grants with safe metadata (never passwords, tokens or message bodies),
 * and hosts the one-click account export and delete flows.
 */
export function SettingsPrivacy({
  t,
  onManageEmail,
}: {
  t: (k: StringKey, fallback?: string) => string;
  onManageEmail?: () => void;
}) {
  const statusQuery = useQuery({
    queryKey: ['me', 'email'],
    queryFn: fetchEmailStatus,
    staleTime: 30_000,
    retry: 1,
  });
  const status = statusQuery.data;
  const connections = status?.connections ?? [];

  return (
    <div className="space-y-6">
      <Panel title={t('settings.dataControls', 'Connected mailboxes and access')}>
        <p className="text-sm text-secondary">
          {status?.privacy_notice ??
            'Your mailbox is private to you. Stawi Hire (employers) never gets access to your inbox or connected email.'}
        </p>
        <p className="mt-2 text-sm text-secondary">
          {status?.read_only_notice ??
            'Stawi CV only reads mail you allow to detect application updates. It never sends or replies from your mailbox.'}
        </p>
        <p className="mt-2 text-xs text-secondary">
          This page shows safe mailbox metadata only: no passwords, provider tokens or full emails.
          Disconnecting a mailbox or revoking a grant removes Stawi CV&apos;s access in the shared
          Mailbox Service.
        </p>

        {statusQuery.isLoading && (
          <p className="mt-4 text-sm text-secondary">Loading your connected mailboxes…</p>
        )}
        {statusQuery.isError && (
          <p role="alert" className="callout-danger mt-4">
            We could not load your connected mailboxes just now. Check your connection and try
            again.
          </p>
        )}
        {status && !status.configured && (
          <p
            role="status"
            className="mt-4 rounded-md border border-muted bg-surface-muted px-3 py-2 text-sm"
          >
            Connected email is not enabled on this deployment yet.
          </p>
        )}
        {status?.configured && connections.length === 0 && (
          <p className="mt-4 text-sm text-secondary">
            No connected mailboxes. Connect one in Email settings to detect application updates from
            your inbox.
          </p>
        )}
        {connections.length > 0 && (
          <ul className="mt-4 space-y-4">
            {connections.map((connection) => (
              <MailboxSummary key={connection.id} connection={connection} />
            ))}
          </ul>
        )}

        {status?.configured && onManageEmail && (
          <div className="mt-4">
            <Button variant="secondary" onClick={onManageEmail}>
              Manage in Email settings
            </Button>
          </div>
        )}
      </Panel>

      <SettingsHireStories />
      <ExportDataPanel t={t} />
      <DeleteAccountPanel t={t} />
    </div>
  );
}
