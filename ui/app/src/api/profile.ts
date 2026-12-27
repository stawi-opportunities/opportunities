import type { PlanId } from '@/utils/plans';
import { authRuntime } from '@/auth/runtime';
import type { ProfileFieldsPayload } from '@/utils/structuredCV';
import { passEnd, type LegacySubscriptionFields } from '@/api/candidates';

export type { ProfileFieldsPayload };

// Profile & onboarding API calls — all auth'd via @stawi/auth-runtime.
// The runtime owns the JWT; every call uses runtime.fetch() or
// runtime.upload(). Multipart with file + text fields isn't supported,
// which is why onboarding sends profile text via fetch() and the CV
// via a separate upload() call.

// ── Onboarding ────────────────────────────────────────────────────

/** Matches the Go onboardBody shape (JSON, no file). */
export interface OnboardingPayload {
  target_job_title: string;
  experience_level: string;
  job_search_status: string;
  salary_range?: string;
  wants_ats_report: boolean;
  preferred_regions: string[];
  preferred_timezones: string[];
  preferred_languages: string[];
  job_types: string[];
  country: string;
  plan: PlanId;
  agree_terms: boolean;
  salary_min?: number;
  salary_max?: number;
  us_work_auth?: boolean | null;
  needs_sponsorship?: boolean | null;
  currency?: string;
  /** Free-text town ("Kisumu"); older backends ignore it. */
  town?: string;
  /** Optional phone; stored as a ProfileService contact, never on the row. */
  phone?: string;
  /** The country the seeker said the number is from (ISO-2). */
  phone_country?: string;
  /** Opt in to match alerts on WhatsApp. */
  whatsapp_alerts?: boolean;
  /**
   * Occupation answers of the simple (no-CV) path: years, live_in,
   * driving_licence, own_motorbike (pkg/domain/work_details.go).
   */
  work_details?: Record<string, string>;
}

/**
 * POST /candidates/onboard — creates the CandidateProfile row from
 * the text fields. CV upload is a separate PUT /me/cv call (required
 * because the v1 runtime can't send multipart-with-text-fields).
 */
function isNotFound(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = err instanceof Error ? err.message : String(err);
  return code === 'API_NOT_FOUND' || /404|not found/i.test(msg);
}

export async function submitOnboarding(
  payload: OnboardingPayload
): Promise<{ id: string; profile_id: string }> {
  // Prefer the canonical /matching prefix; fall back to legacy top-level path.
  // Gateway only mounts matching under /matching/* (bare /candidates/* is no_route).
  return authRuntime().fetch('/matching/candidates/onboard', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

/** AI sectioning state of the latest upload (GET /me/cv, PUT /me/cv 202). */
export type CVStructureStatus = 'processing' | 'done' | 'failed';

/**
 * PUT /me/cv — uploads the CV via multipart `file`.
 * Server: extract text → files service (or archive) → placement summary,
 * then queues AI sectioning and answers 202 with structure_status
 * "processing". Poll GET /me/cv (waitForCVStructure) until it is "done"
 * (profile_fields + filled_fields) or "failed" (structure_error).
 * Response includes extracted_text for immediate chat inference.
 */
export interface UploadCVResult {
  ok: boolean;
  cv_length: number;
  filename?: string;
  /** Plain text extracted server-side — feed into chat inference immediately. */
  extracted_text?: string;
  cv_version?: number;
  /** Platform files-service media id (preferred storage). */
  file_id?: string;
  content_uri?: string;
  content_hash?: string;
  /** "files" | "archive" | "local" */
  storage?: string;
  /** Combined qualifications + preferences summary after sync rebuild. */
  placement_summary?: string;
  placement_ready?: boolean;
  missing?: string[];
  /** Profile field keys auto-filled from this upload (empty slots only). */
  filled_fields?: string[];
  /** Post-merge hub bag for immediate UI hydration without a second GET. */
  profile_fields?: ProfileFieldsPayload;
  /** Always "ai" when fully_processed. */
  structure_source?: string;
  /**
   * Standalone CV contacts (CreateContact). Not for checkout/notify.
   * Identity contacts stay on the person profile.
   */
  platform_contacts?: { id: string; detail: string }[];
  /** Stored contact ids on the candidate row. */
  cv_contact_ids?: string[];
  /** True only after AI sectioning + profile merge (never on the 202). */
  fully_processed?: boolean;
  /** "processing" on the 202; GET /me/cv reports the outcome. */
  structure_status?: CVStructureStatus;
  /** The queued sectioning job. */
  structure_job_id?: string;
  /** Platform profile id used as files accessor_id. */
  profile_id?: string;
}

export async function uploadCV(file: File): Promise<UploadCVResult> {
  return authRuntime().upload('/matching/me/cv', file);
}

/** Current CV from files service + placement summary (no separate document index). */
export interface MeCVDocument {
  ok: boolean;
  present: boolean;
  cv_version?: number;
  file_id?: string;
  content_uri?: string;
  content_hash?: string;
  cv_length?: number;
  extracted_text?: string;
  /** Placement summary is complete enough for matching. */
  placement_ready?: boolean;
  /** Latest upload's AI sectioning; absent before any async upload. */
  structure_status?: CVStructureStatus;
  structure_job_id?: string;
  /** structure_failed | profile_missing | superseded | timeout */
  structure_error?: string;
  /** Profile field keys the merge filled (done). */
  filled_fields?: string[];
  /** Merged hub fields (done only). */
  profile_fields?: ProfileFieldsPayload;
  fully_processed?: boolean;
}

export async function fetchMeCV(): Promise<MeCVDocument | null> {
  try {
    return await authRuntime().fetch<MeCVDocument>('/matching/me/cv');
  } catch {
    return null;
  }
}

// ── Candidate profile ─────────────────────────────────────────────

/** Subset of CandidateProfile the UI consumes. */
export interface CandidateSummary {
  profile_id: string;
  status: string;
  current_title: string;
  preferred_countries: string;
  preferred_regions: string;
  remote_preference: string;
  languages: string;
  plan_id: string;
  subscription: string;
}

/**
 * Authed candidate summary for feed personalisation / banners.
 *
 * Gateway only routes matching under `/matching/*`. There is no bare
 * `GET /me` on api.stawi.org (that 404s as `no_route`). We load the
 * structured profile-fields bag and map the fields callers need.
 */
export async function fetchCandidate(): Promise<CandidateSummary | null> {
  const pf = await fetchProfileFields();
  if (!pf) return null;
  return {
    profile_id: pf.candidate_id ?? '',
    status: '',
    current_title: pf.current_title ?? pf.target_job_title ?? '',
    preferred_countries: (pf.preferred_countries ?? []).join(','),
    preferred_regions: (pf.preferred_regions ?? []).join(','),
    remote_preference: pf.remote_preference ?? '',
    languages: (pf.languages ?? []).join(';'),
    plan_id: '',
    subscription: '',
  };
}

// ── Subscription ──────────────────────────────────────────────────

// ── Settings ───────────────────────────────────────────────────────

export interface ProfilePayload {
  name: string;
  current_title?: string;
  phone?: string;
}

export type DigestCadence = 'twice_daily' | 'daily' | 'weekly' | 'off';

export interface NotificationPrefs {
  email_digest: DigestCadence;
  /**
   * Instant match alerts as they are in effect: on for a subscriber until
   * they turn them off. A PUT that leaves it out keeps it; one that sends it
   * records a choice when it differs from this value (or the seeker chose
   * before).
   */
  match_alerts?: boolean;
  weekly_summary: boolean;
  marketing_emails: boolean;
  /**
   * Messages on your phone. Sent together or not at all: a PUT without them
   * keeps the seeker's choice. Until `channels_chosen`, GET reports what
   * happens today (WhatsApp first, SMS when WhatsApp does not work).
   */
  whatsapp?: boolean;
  sms?: boolean;
  /** Read-only: the seeker has set the phone channels in Settings. */
  channels_chosen?: boolean;
  /**
   * Read-only: false while the channel cannot deliver yet (shown as coming
   * soon; messages go to email). Absent means available.
   */
  whatsapp_available?: boolean;
  sms_available?: boolean;
}

/**
 * PUT profile name/title — via profile-fields (gateway /matching/…).
 */
export async function updateProfile(payload: ProfilePayload): Promise<{ ok: boolean }> {
  await updateProfileFields({
    name: payload.name,
    current_title: payload.current_title,
  });
  return { ok: true };
}

// ── Structured profile fields (CV editor + match preferences) ─────

// Only gateway-routed paths. Bare /me/* and /api/me/* return no_route 404s.
const PROFILE_FIELDS_PATHS = [
  '/matching/me/profile-fields',
  '/matching/api/me/profile-fields',
] as const;

/**
 * GET profile-fields — full ATS/CV + preference bag for the CV hub.
 */
export async function fetchProfileFields(): Promise<ProfileFieldsPayload | null> {
  for (const path of PROFILE_FIELDS_PATHS) {
    try {
      return await authRuntime().fetch<ProfileFieldsPayload>(path, { method: 'GET' });
    } catch (err) {
      if (isNotFound(err)) continue;
      // Profile missing is fine for new users; other errors soft-fail to empty UI.
      return null;
    }
  }
  return null;
}

/**
 * PUT profile-fields — save structured CV sections and/or match preferences.
 */
export async function updateProfileFields(
  payload: ProfileFieldsPayload
): Promise<{ ok: boolean } & ProfileFieldsPayload> {
  let lastErr: unknown;
  for (const path of PROFILE_FIELDS_PATHS) {
    try {
      return await authRuntime().fetch<{ ok: boolean } & ProfileFieldsPayload>(path, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
    } catch (err) {
      lastErr = err;
      if (!isNotFound(err)) throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('profile-fields unavailable');
}

const NOTIFICATION_PATHS = [
  '/matching/me/notifications',
  '/matching/api/me/notifications',
] as const;

/**
 * GET notifications — digest / alert preferences (gateway /matching/… first).
 */
export async function fetchNotificationPrefs(): Promise<NotificationPrefs> {
  let lastErr: unknown;
  for (const path of NOTIFICATION_PATHS) {
    try {
      return await authRuntime().fetch<NotificationPrefs>(path, { method: 'GET' });
    } catch (err) {
      lastErr = err;
      if (isNotFound(err)) continue;
      throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('notifications unavailable');
}

/**
 * PUT notifications — digest schedule (gateway /matching/… first).
 */
export async function updateNotificationPrefs(
  prefs: NotificationPrefs
): Promise<{ ok: boolean } & Partial<NotificationPrefs>> {
  let lastErr: unknown;
  for (const path of NOTIFICATION_PATHS) {
    try {
      return await authRuntime().fetch(path, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(prefs),
      });
    } catch (err) {
      lastErr = err;
      if (isNotFound(err)) continue;
      throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('notifications unavailable');
}

/**
 * POST /me/change-password — change password (requires current password).
 */
export async function changePassword(
  currentPassword: string,
  newPassword: string
): Promise<{ ok: boolean }> {
  // Account password lives on identity auth — not matching gateway.
  // Prefer matching alias only if wired; otherwise surface a clear error.
  return authRuntime().fetch('/matching/me/change-password', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }),
  });
}

/**
 * POST /matching/me/export-data — everything Stawi CV holds about the seeker
 * for job matching, as one JSON document (the caller saves it as a file).
 */
export async function exportMyData(): Promise<Record<string, unknown>> {
  return authRuntime().fetch('/matching/me/export-data', { method: 'POST', timeoutMs: 60_000 });
}

export interface DeleteAccountResult {
  deleted: boolean;
  /** Rows removed per table. */
  removed?: Record<string, number>;
  /** What stays, in plain words. */
  kept?: string[];
}

/**
 * DELETE /matching/me — removes everything the seeker owns on the
 * opportunities side. The sign-in account itself is not touched. Refused
 * with 409 plan_renews while a monthly plan still renews and 409
 * payment_pending while a payment is in progress.
 */
export async function deleteAccount(): Promise<DeleteAccountResult> {
  return authRuntime().fetch('/matching/me', { method: 'DELETE', timeoutMs: 60_000 });
}

/** A problem+json answer read back from an API error. */
export interface ApiProblem {
  status?: number;
  title?: string;
  detail?: string;
}

/**
 * Reads the status and problem+json body @stawi/auth-runtime embeds in the
 * errors it throws ("API 409: {...}"). Returns {} when there is none.
 */
export function apiProblem(err: unknown): ApiProblem {
  const raw = err instanceof Error ? err.message : typeof err === 'string' ? err : '';
  const out: ApiProblem = {};
  const status = /\b([1-5]\d\d)\b/.exec(raw);
  if (status) out.status = Number(status[1]);
  const start = raw.indexOf('{');
  if (start >= 0) {
    try {
      const body = JSON.parse(raw.slice(start)) as ApiProblem;
      if (typeof body.status === 'number') out.status = body.status;
      if (typeof body.title === 'string') out.title = body.title;
      if (typeof body.detail === 'string') out.detail = body.detail;
    } catch {
      /* not JSON */
    }
  }
  return out;
}

export type SubscriptionKind = 'subscription' | 'pass' | '';

export interface MeSubscription {
  plan: string | null;
  /**
   * "paused": a monthly subscription whose month ended without a renewal.
   * The free tier applies and the plan is kept; renewing (POST
   * /billing/renew) restores it at once. Older servers sent "past_due" for
   * it; fetchMeSubscription reads that as "paused".
   */
  status: 'none' | 'active' | 'paused' | 'suspended' | 'cancelled' | 'trial';
  /** End of the current paid period (a subscription renews then; a legacy pass ends then). */
  access_until?: string;
  /**
   * Subscription: renewal was cancelled. Legacy pass: the "buy another month"
   * reminders are off. Either way access still runs to access_until.
   */
  cancel_at_period_end?: boolean;
  /** True when a monthly subscription will renew; false for a legacy pass or a cancelled renewal. */
  renews?: boolean;
  /**
   * When billing charges the next renewal (only while renews). Can be
   * earlier than access_until: carried pass days extend access past it.
   */
  next_charge_at?: string;
  /** When a paused plan's paid access ended (status "paused" only). */
  paused_since?: string;
  /** "subscription": monthly billing subscription. "pass": legacy one-month pass. "" or missing: unknown (treated as a pass). */
  kind?: SubscriptionKind;
  agent?: { name: string; email: string } | null;
  queued_matches: number;
  delivered_this_week: number;
  /**
   * Server verdict on the onboarding minimum (job wanted + country).
   * Undefined when the backend predates it: the UI then never forces
   * onboarding (see utils/onboardingGate.ts).
   */
  onboarding?: OnboardingStatus;
}

/** GET /me/subscription `onboarding`: complete, or which answers are missing. */
export interface OnboardingStatus {
  complete: boolean;
  /** Server keys: "target_job_title", "country". */
  missing: string[];
}

/** Accept only a well-formed `onboarding` object; anything else is "unknown". */
export function parseOnboardingStatus(raw: unknown): OnboardingStatus | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const o = raw as { complete?: unknown; missing?: unknown };
  if (typeof o.complete !== 'boolean') return undefined;
  const missing = Array.isArray(o.missing)
    ? o.missing.filter((m): m is string => typeof m === 'string')
    : [];
  return { complete: o.complete, missing };
}

/**
 * Reads the server's status, mapping the legacy "past_due" to "paused".
 * Anything else passes through (an unknown value is surfaced, not hidden
 * as "none").
 */
function normalizeStatus(raw: string | undefined): MeSubscription['status'] {
  if (raw === 'past_due') return 'paused';
  return (raw || 'none') as MeSubscription['status'];
}

/**
 * GET /me/subscription — auth'd.
 *
 * Tries gateway paths used in prod (/matching/me/… first). Throws on hard
 * failure so callers can distinguish unpaid from network errors — but never
 * invents status "none" from a 5xx (that re-prompted paid users).
 */
export async function fetchMeSubscription(): Promise<MeSubscription> {
  const normalize = (
    body: Omit<MeSubscription, 'status'> & { status?: string } & LegacySubscriptionFields
  ): MeSubscription => ({
    plan: body.plan ?? null,
    status: normalizeStatus(body.status),
    access_until: passEnd(body),
    cancel_at_period_end: Boolean(body.cancel_at_period_end),
    renews: Boolean(body.renews),
    next_charge_at: body.next_charge_at || undefined,
    paused_since: body.paused_since || undefined,
    kind: body.kind === 'subscription' || body.kind === 'pass' ? body.kind : '',
    agent: body.agent ?? null,
    queued_matches: body.queued_matches ?? 0,
    delivered_this_week: body.delivered_this_week ?? 0,
    onboarding: parseOnboardingStatus(body.onboarding),
  });

  const paths = ['/matching/me/subscription', '/matching/api/me/subscription'];
  let lastErr: unknown;
  for (const path of paths) {
    try {
      const body = await authRuntime().fetch<Parameters<typeof normalize>[0]>(path);
      return normalize(body);
    } catch (err) {
      lastErr = err;
      const code =
        err && typeof err === 'object' && 'code' in err
          ? String((err as { code: unknown }).code)
          : '';
      const msg = err instanceof Error ? err.message : String(err);
      if (code === 'API_NOT_FOUND' || /404|not found/i.test(msg)) continue;
      throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('subscription lookup failed');
}

/**
 * Polls GET /me/cv until the sectioning job jobId (from the upload's 202)
 * is no longer processing. A GET that still reports an older job (or a
 * stale read) keeps polling. Resolves with the final document, or null
 * when it is still processing after timeoutMs or signal aborts.
 */
export async function waitForCVStructure(
  jobId: string,
  opts: {
    intervalMs?: number;
    timeoutMs?: number;
    signal?: AbortSignal;
    fetchDoc?: () => Promise<MeCVDocument | null>;
  } = {}
): Promise<MeCVDocument | null> {
  const fetchDoc = opts.fetchDoc ?? fetchMeCV;
  const deadline = Date.now() + (opts.timeoutMs ?? 180_000);
  let interval = opts.intervalMs ?? 2_000;
  while (Date.now() < deadline && !opts.signal?.aborted) {
    const doc = await fetchDoc();
    if (opts.signal?.aborted) return null;
    if (
      doc?.structure_job_id === jobId &&
      doc.structure_status &&
      doc.structure_status !== 'processing'
    ) {
      return doc;
    }
    await sleep(interval, opts.signal);
    interval = Math.min(interval * 1.5, 10_000);
  }
  return null;
}

function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const timer = setTimeout(done, ms);
    function done() {
      clearTimeout(timer);
      signal?.removeEventListener('abort', done);
      resolve();
    }
    signal?.addEventListener('abort', done, { once: true });
  });
}

/** HTTP details of a failed CV upload (the runtime throws "API <status>: <body>"). */
export interface UploadErrorInfo {
  status?: number;
  code?: string;
  retryAfterSeconds?: number;
}

export function uploadErrorInfo(err: unknown): UploadErrorInfo {
  const msg = err instanceof Error ? err.message : String(err);
  const m = /API (\d{3}):\s*([\s\S]*)$/.exec(msg);
  if (!m) return {};
  // The runtime truncates the body, so read fields by pattern, not JSON.
  const out: UploadErrorInfo = { status: Number(m[1]) };
  const body = m[2] ?? '';
  const code = /"(?:title|code)"\s*:\s*"([a-z_]+)"/.exec(body);
  if (code) out.code = code[1];
  const retry = /"retry_after_seconds"\s*:\s*(\d+)/.exec(body);
  if (retry) out.retryAfterSeconds = Number(retry[1]);
  return out;
}

/**
 * What to tell the person when a CV upload fails, from the problem code and
 * status (one wording for the CV tab and onboarding).
 */
export function uploadErrorMessage(err: unknown): { text: string; kind: 'error' | 'info' } {
  const msg = err instanceof Error ? err.message : String(err ?? '');
  const info = uploadErrorInfo(err);
  if (info.status === 429 || info.code === 'rate_limited') {
    const mins = Math.max(1, Math.ceil((info.retryAfterSeconds ?? 600) / 60));
    return {
      text: `You have uploaded several CVs in a short time. Try again in about ${mins} minute${mins === 1 ? '' : 's'}.`,
      kind: 'info',
    };
  }
  if (info.status === 413 || info.code === 'document_too_large') {
    return {
      text: 'That file is too large or too complex to read. Try a smaller PDF or DOCX (under 10 MB, text not scans).',
      kind: 'error',
    };
  }
  if (info.code === 'unsupported_document') {
    return {
      text: 'We could not open that Word file. It may have a password or be very old. Save it as PDF or .docx and try again.',
      kind: 'error',
    };
  }
  if (/text_extraction|empty_cv|unsupported/i.test(msg)) {
    return {
      text: 'We could not read that file. Try a PDF, Word or text file with real text (not a photo or scan).',
      kind: 'error',
    };
  }
  if (info.code === 'parser_busy') {
    return { text: "We're busy reading CVs right now. Try again in a minute.", kind: 'info' };
  }
  if (info.code === 'enqueue_failed' || info.code === 'structure_unavailable') {
    return {
      text: 'We could not start reading your CV. Please try again in a few minutes.',
      kind: 'error',
    };
  }
  if (/structure_failed/i.test(msg)) {
    return {
      text: 'AI could not finish sectioning your CV. Please retry — we do not leave a half-imported profile for you to complete by hand.',
      kind: 'error',
    };
  }
  if (/store_failed|502|503|504/i.test(msg)) {
    return {
      text: 'Upload hit a storage issue. Please retry in a moment — if it persists, contact support.',
      kind: 'error',
    };
  }
  if (/not authenticated|TOKEN|401/i.test(msg)) {
    return { text: 'Session expired — sign in again, then re-upload your CV.', kind: 'error' };
  }
  return { text: 'Could not upload your CV. Please try again.', kind: 'error' };
}

/** The seeker's opt-in to being found by employers in Stawi CV Hire. */
export interface EmployerDiscovery {
  discoverable: boolean;
  /** When they opted in (only while discoverable). */
  since?: string;
}

const EMPLOYER_DISCOVERY_PATH = '/matching/me/employer-discovery';

/** GET /me/employer-discovery. */
export async function fetchEmployerDiscovery(): Promise<EmployerDiscovery> {
  return authRuntime().fetch<EmployerDiscovery>(EMPLOYER_DISCOVERY_PATH, { method: 'GET' });
}

/** The seeker has no profile yet, so there is nothing to make findable. */
export class NoProfileError extends Error {}

/**
 * PUT /me/employer-discovery: opt in (true) or withdraw (false). A 404
 * (no profile yet) is a NoProfileError.
 */
export async function updateEmployerDiscovery(discoverable: boolean): Promise<EmployerDiscovery> {
  try {
    return await authRuntime().fetch<EmployerDiscovery>(EMPLOYER_DISCOVERY_PATH, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ discoverable }),
    });
  } catch (err) {
    if (isNotFound(err)) throw new NoProfileError('create your profile first');
    throw err;
  }
}
