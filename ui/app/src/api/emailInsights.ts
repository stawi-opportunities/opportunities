import { authRuntime } from '@/auth/runtime';
import { apiProblem } from '@/api/profile';

// Connected-email settings + application insight signals. Stawi CV's backend
// proxies everything to the shared Mailbox Service; the browser never sees
// provider tokens or mailbox passwords after submission.

export interface ImapSettings {
  imap_host: string;
  imap_port: number;
  imap_tls_mode: string;
  username: string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: string;
  smtp_username?: string;
  smtp_configured?: boolean;
}

export interface EmailGrant {
  id: string;
  connection_id: string;
  consumer: string;
  purpose: string;
  scopes: string[];
  status: string;
  created_at?: string;
  revoked_at?: string;
}

export interface EmailConnection {
  id: string;
  provider: string;
  address: string;
  status: string;
  provider_scopes: string[];
  backfill_window_days: number;
  last_sync_at?: string;
  last_error_code?: string;
  verified: boolean;
  created_at?: string;
  updated_at?: string;
  imap?: ImapSettings;
  grants: EmailGrant[];
}

export interface EmailSignal {
  id: string;
  connection_id: string;
  mailbox_message_id: string;
  thread_id?: string;
  application_id?: string;
  opportunity_id?: string;
  signal_kind: string;
  confidence: number;
  stage_suggestion?: string;
  employer?: string;
  role?: string;
  deadline?: string;
  event_time?: string;
  location?: string;
  meeting_link?: string;
  sender?: string;
  sender_domain?: string;
  sender_verified: boolean;
  excerpt?: string;
  status: string;
  confirmation_source?: string;
  received_at: string;
  confirmed_at?: string;
  fields?: Record<string, unknown>;
}

export interface EmailStatus {
  configured: boolean;
  consumer: string;
  oauth_providers: string[];
  connections: EmailConnection[];
  signals: EmailSignal[];
  suggested_count: number;
  read_only_notice: string;
  privacy_notice: string;
}

export interface ImapConnectInput {
  imap_host: string;
  imap_port?: number;
  imap_tls_mode?: string;
  username: string;
  password: string;
  email_address?: string;
  smtp_host?: string;
  smtp_port?: number;
  smtp_tls_mode?: string;
  smtp_username?: string;
  smtp_password?: string;
  backfill_window_days?: number;
}

export interface OAuthStartResult {
  authorization_url: string;
  state: string;
  expires_at?: string;
}

export function emailProblem(err: unknown): string {
  const p = apiProblem(err);
  if (p.detail) return p.detail;
  if (p.status === 401) return 'Your session expired. Sign in again, then try once more.';
  if (p.status === 503) {
    return 'Connected email is unavailable right now. Please try again shortly.';
  }
  return 'Could not complete that email request. Check your connection and try again.';
}

export async function fetchEmailStatus(): Promise<EmailStatus> {
  return authRuntime().fetch<EmailStatus>('/matching/me/email', { method: 'GET' });
}

export async function connectImap(
  input: ImapConnectInput
): Promise<{ connection: EmailConnection }> {
  return authRuntime().fetch('/matching/me/email/connect/imap', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
    timeoutMs: 60_000,
  });
}

export async function startEmailOAuth(provider: 'gmail' | 'microsoft'): Promise<OAuthStartResult> {
  return authRuntime().fetch('/matching/me/email/connect/oauth', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ provider }),
    timeoutMs: 30_000,
  });
}

export async function updateImapCredentials(
  connectionId: string,
  input: Partial<ImapConnectInput>
): Promise<{ connection: EmailConnection }> {
  return authRuntime().fetch(
    `/matching/me/email/connections/${encodeURIComponent(connectionId)}/credentials`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
      timeoutMs: 60_000,
    }
  );
}

export async function pauseConnection(
  connectionId: string
): Promise<{ connection: EmailConnection }> {
  return authRuntime().fetch(
    `/matching/me/email/connections/${encodeURIComponent(connectionId)}/pause`,
    { method: 'POST' }
  );
}

export async function resumeConnection(
  connectionId: string
): Promise<{ connection: EmailConnection }> {
  return authRuntime().fetch(
    `/matching/me/email/connections/${encodeURIComponent(connectionId)}/resume`,
    { method: 'POST' }
  );
}

export async function disconnectConnection(
  connectionId: string
): Promise<{ connection: EmailConnection }> {
  return authRuntime().fetch(`/matching/me/email/connections/${encodeURIComponent(connectionId)}`, {
    method: 'DELETE',
    timeoutMs: 30_000,
  });
}

export async function revokeEmailGrant(grantId: string): Promise<void> {
  await authRuntime().fetch(`/matching/me/email/grants/${encodeURIComponent(grantId)}`, {
    method: 'DELETE',
  });
}

export async function confirmSignal(
  signalId: string,
  stage?: string
): Promise<{ signal: EmailSignal }> {
  return authRuntime().fetch(`/matching/me/email/signals/${encodeURIComponent(signalId)}/confirm`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(stage ? { stage } : {}),
  });
}

export async function correctSignal(
  signalId: string,
  stage: string
): Promise<{ signal: EmailSignal }> {
  return authRuntime().fetch(`/matching/me/email/signals/${encodeURIComponent(signalId)}/correct`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ stage }),
  });
}

export async function ignoreSignal(signalId: string): Promise<{ signal: EmailSignal }> {
  return authRuntime().fetch(`/matching/me/email/signals/${encodeURIComponent(signalId)}/ignore`, {
    method: 'POST',
  });
}
