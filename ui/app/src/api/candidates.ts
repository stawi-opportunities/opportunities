import type { PlanId } from '@/utils/plans';
import { authRuntime } from '@/auth/runtime';
import type { FitExplanation } from '@/types/fitExplanation';

// All auth'd candidate-service API calls go through the shared runtime.
// @stawi/auth-runtime 1.0+ owns the token (no getAccessToken export),
// so we can't forge Bearer headers ourselves ΓÇö every call uses
// `runtime.fetch()` (JSON / string / ArrayBuffer bodies only) or
// `runtime.upload()` (single-file body). Multipart with file + text
// fields isn't supported, which is why onboarding sends profile text
// via fetch() and the CV via a separate upload() call.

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
}

/**
 * POST /candidates/onboard ΓÇö creates the CandidateProfile row from
 * the text fields. CV upload is a separate PUT /me/cv call (required
 * because the v1 runtime can't send multipart-with-text-fields).
 */
export async function submitOnboarding(
  payload: OnboardingPayload
): Promise<{ id: string; profile_id: string }> {
  return authRuntime().fetch('/matching/candidates/onboard', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

/**
 * PUT /me/cv ΓÇö uploads the CV file as the raw request body.  The
 * server re-extracts text + scores the CV in the background; the
 * response carries the updated candidate row.
 */
export async function uploadCV(file: File): Promise<{ ok: boolean; cv_length: number }> {
  return authRuntime().upload('/matching/me/cv', file);
}

// ΓöÇΓöÇ Billing ΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇ

export interface BillingPlan {
  id: PlanId;
  name: string;
  description: string;
  interval: string;
  amount: number;
  currency: string;
  usd_cents: number;
}

/**
 * Payment route of a checkout. New checkouts are always `CHECKOUT` (the hosted
 * checkout page picks the method). `FLUTTERWAVE` is only read: older stored
 * checkouts carry it, and Flutterwave is retired.
 */
export type BillingRoute = 'CHECKOUT' | 'FLUTTERWAVE';

export interface BillingPlansResponse {
  country: string;
  route: BillingRoute;
  plans: BillingPlan[];
}

/** GET /billing/plans ΓÇö public; no auth.  Use native fetch() for
 *  consistency with the R2-origin calls that don't need a token. */
export async function fetchBillingPlans(): Promise<BillingPlansResponse> {
  const base = getCandidatesOrigin();
  const res = await fetch(`${base}/matching/billing/plans`, { credentials: 'omit' });
  if (!res.ok) throw new Error(`fetchBillingPlans: HTTP ${res.status}`);
  return (await res.json()) as BillingPlansResponse;
}

export type CheckoutStatus = 'redirect' | 'pending' | 'paid' | 'failed';

export interface CheckoutResponse {
  status: CheckoutStatus;
  route: BillingRoute;
  redirect_url: string;
  prompt_id: string;
  subscription_id: string;
  amount: number;
  currency: string;
  country: string;
  plan_id: PlanId;
  error: string;
}

export interface CheckoutCreateInput {
  plan_id: PlanId;
  email?: string;
  phone?: string;
}

/** POST /billing/checkout — auth'd. */
export async function createCheckout(input: CheckoutCreateInput): Promise<CheckoutResponse> {
  return authRuntime().fetch('/matching/billing/checkout', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      plan_id: input.plan_id,
      email: input.email ?? '',
      phone: input.phone ?? '',
    }),
  });
}

export interface CheckoutStatusResponse {
  status: CheckoutStatus;
  redirect_url: string;
  subscription_id: string;
  error: string;
}

/** GET /billing/checkout/status?prompt_id=ΓÇª ΓÇö auth'd long-poll. */
export async function pollCheckoutStatus(promptId: string): Promise<CheckoutStatusResponse> {
  return authRuntime().fetch(
    `/matching/billing/checkout/status?prompt_id=${encodeURIComponent(promptId)}`
  );
}

// ΓöÇΓöÇ /me/subscription ΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇ

/** Fields older backends sent before one-month passes (PR 259); read as fallbacks during rollout. */
export interface LegacySubscriptionFields {
  renews_at?: string;
  next_billing?: string;
  effective_date?: string;
}

/** When the pass ends: access_until, else what older backends called it. */
export function passEnd(
  body: { access_until?: string | null } & LegacySubscriptionFields
): string | undefined {
  return (
    body.access_until || body.renews_at || body.next_billing || body.effective_date || undefined
  );
}

// GET /me/subscription lives in api/profile.ts (one normaliser for every
// caller, including the onboarding verdict).
export { fetchMeSubscription, type MeSubscription, type SubscriptionKind } from '@/api/profile';

// ΓöÇΓöÇ /me/onboarding ΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇ

/** The wizard's persisted form values. Shape mirrors the Onboarding.tsx
 *  FormValues minus file (`cv`) and the agree-terms boolean (those are
 *  set on the final submit, not autosaved). Keep field names matching
 *  the form so we can `form.reset(fields)` on resume. */
export interface OnboardingDraftFields {
  target_job_title?: string;
  experience_level?: 'entry' | 'junior' | 'mid' | 'senior' | 'lead' | 'executive';
  job_search_status?: 'actively_looking' | 'open_to_offers' | 'casually_browsing';
  salary_range?: string;
  salary_min?: number;
  salary_max?: number;
  currency?: string;
  wants_ats_report?: boolean;
  preferred_regions?: string[];
  preferred_countries?: string[];
  preferred_timezones?: string[];
  preferred_languages?: string[];
  job_types?: string[];
  country?: string;
  /** Free-text town from the onboarding form ("Kisumu"). */
  town?: string;
  linkedin?: string;
  extra_info?: string;
  plan?: 'starter' | 'managed';
}

/** Optional listing widget attached to a chat turn (job rail). */
export type ChatOpportunityCard = {
  title: string;
  subtitle?: string;
  href: string;
  apply_url?: string;
  opportunity_id?: string;
  slug?: string;
};

export interface OnboardingChatMessage {
  role: 'user' | 'assistant';
  content: string;
  /** Reusable job card widget (opportunity side-chat). */
  card?: ChatOpportunityCard;
}

export interface OnboardingDraft {
  step: 1 | 2 | 3;
  fields: OnboardingDraftFields;
  /** Persisted preference-chat transcript (always available for resume/refine). */
  messages?: OnboardingChatMessage[];
  updated_at?: string;
}

/** GET /matching/me/onboarding — never throws; returns the canonical
 *  empty draft on any failure so the wizard mount is non-blocking. */
export async function fetchOnboardingDraft(): Promise<OnboardingDraft> {
  const empty: OnboardingDraft = { step: 1, fields: {}, messages: [] };
  try {
    const body = await authRuntime().fetch<OnboardingDraft>('/matching/me/onboarding');
    return {
      step: body.step ?? 1,
      fields: body.fields ?? {},
      messages: Array.isArray(body.messages) ? body.messages : [],
      updated_at: body.updated_at,
    };
  } catch {
    return empty;
  }
}

/** PUT /matching/me/onboarding — fire-and-forget autosave. When messages
 *  are omitted the server keeps the stored transcript. */
export async function saveOnboardingDraft(
  step: 1 | 2 | 3,
  fields: OnboardingDraftFields,
  messages?: OnboardingChatMessage[]
): Promise<void> {
  await authRuntime().fetch('/matching/me/onboarding', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      step,
      fields,
      ...(messages ? { messages } : {}),
    }),
  });
}

// ── /me/chat ──────────────────────────────────────────────────────────────
// Shared preference / intake conversation. Onboarding, dashboard refine, and
// opportunity side-chat all embed the same widget and hit this endpoint.

export interface OnboardingChatFields {
  target_job_title?: string;
  experience_level?: string;
  job_search_status?: string;
  salary_min?: number | null;
  salary_max?: number | null;
  currency?: string;
  preferred_regions?: string[];
  /** Countries to source / notify opportunities from. */
  preferred_countries?: string[];
  preferred_timezones?: string[];
  preferred_languages?: string[];
  /** Kinds of jobs to notify about (Full-time, Contract, …). */
  job_types?: string[];
  /** Where the seeker wants to work: remote, hybrid, onsite. */
  work_modes?: string[];
  country?: string;
  /** Free-text town from the onboarding form ("Kisumu"). */
  town?: string;
  /** LinkedIn URL or handle — optional only; does not unlock readiness. */
  linkedin?: string;
  /** CV paste / skills summary (required for capabilities). */
  extra_info?: string;
}

export interface OnboardingChatFieldStatus {
  ok: boolean;
  value?: string;
  reason?: string;
}

export interface OnboardingChatResponse {
  reply: string;
  fields: OnboardingChatFields;
  missing: string[];
  ready: boolean;
  /** Full transcript after this turn (server-persisted when Drafts are wired). */
  messages?: OnboardingChatMessage[];
  /** Per-required-field assessment from the server (authoritative). */
  field_status?: Record<string, OnboardingChatFieldStatus>;
  /** How fields were filled: llm | heuristic | llm+heuristic */
  source?: string;
  /** Combined qualifications + preferences document used for matching. */
  placement_summary?: string;
  placement_ready?: boolean;
  /** Current listing widget for opportunity side-chat. */
  card?: ChatOpportunityCard;
}

/** Optional job-in-view context for opportunity side-chat. */
export type OpportunityChatContext = {
  id?: string;
  slug?: string;
  title?: string;
  issuing_entity?: string;
  location?: string;
  description?: string;
  kind?: string;
  apply_url?: string;
};

export type SendMeChatInput = {
  message: string;
  history?: OnboardingChatMessage[];
  draft?: OnboardingChatFields;
  /** Structured LinkedIn from composer (optional). */
  linkedin?: string;
  /** Extracted CV plain text from file picker (optional). */
  cv_text?: string;
  cv_filename?: string;
  /** "placement" (default) or "opportunity" for listing side-chat. */
  context?: 'placement' | 'opportunity';
  /** When context=opportunity, the listing currently in view. */
  opportunity?: OpportunityChatContext;
  /**
   * Preference fields the seeker confirmed with an explicit action this turn.
   * In opportunity side-chat other preference changes are kept only when the
   * seeker's own message states them.
   */
  confirm_fields?: string[];
};

/**
 * POST /matching/me/chat — one conversational turn via the platform chat-agent.
 *
 * Failures surface honestly (no silent client-side canned heuristic). Callers
 * must show the error to the user so they know the turn was not processed.
 */
export async function sendMeChat(input: SendMeChatInput): Promise<OnboardingChatResponse> {
  return await authRuntime().fetch<OnboardingChatResponse>('/matching/me/chat', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      message: input.message,
      history: input.history ?? [],
      draft: input.draft ?? {},
      linkedin: input.linkedin ?? '',
      cv_text: input.cv_text ?? '',
      cv_filename: input.cv_filename ?? '',
      context: input.context ?? 'placement',
      opportunity: input.opportunity ?? undefined,
    }),
    // LLM turns can be slow on free-tier inference.
    timeoutMs: 90_000,
  });
}

/** Extract a human-readable detail from API/auth errors (problem+json or message). */
export function chatErrorMessage(err: unknown): string {
  if (!err) return "I couldn't process that message. Please try again.";
  const anyErr = err as { message?: string; code?: string; body?: string };
  const raw = typeof anyErr.message === 'string' ? anyErr.message : String(err);
  // AuthError embeds body snippet: "API 502: {\"detail\":\"...\"}"
  const jsonStart = raw.indexOf('{');
  if (jsonStart >= 0) {
    try {
      const parsed = JSON.parse(raw.slice(jsonStart)) as { detail?: string; title?: string };
      if (parsed.detail?.trim()) return parsed.detail.trim();
    } catch {
      /* ignore */
    }
  }
  if (anyErr.body) {
    try {
      const parsed = JSON.parse(anyErr.body) as { detail?: string };
      if (parsed.detail?.trim()) return parsed.detail.trim();
    } catch {
      /* ignore */
    }
  }
  if (/API_UNAUTHORIZED|401/i.test(raw) || anyErr.code === 'API_UNAUTHORIZED') {
    return 'Your session expired. Please sign in again to continue onboarding.';
  }
  if (/timeout|NETWORK_TIMEOUT/i.test(raw) || anyErr.code === 'NETWORK_TIMEOUT') {
    return "That took too long — I couldn't finish processing. Please try again.";
  }
  if (/Failed to fetch|NETWORK_ERROR/i.test(raw) || anyErr.code === 'NETWORK_ERROR') {
    return "I can't reach the assistant right now (network error). Check your connection and try again.";
  }
  if (/502|503|504|API_SERVER_ERROR|chat_agent/i.test(raw) || anyErr.code === 'API_SERVER_ERROR') {
    return "I couldn't process that with the assistant just now. Nothing from this turn was saved — please try again.";
  }
  // Avoid dumping raw stack-ish messages into the chat bubble.
  if (raw.length > 220 || /^API \d+:/.test(raw)) {
    return "I couldn't process that message. Please try again in a moment.";
  }
  return raw;
}

// ── /me/opportunities ΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇ

export type OpportunityFilter = 'all' | 'matches' | 'starred' | 'applied';

export interface ApplicationSummary {
  status: 'applied' | 'responded' | 'interview' | 'offer' | 'rejected' | 'hired' | string;
  applied_at: string;
  last_event_at: string;
  method: 'auto' | 'manual' | string;
  /** The seeker's own stage (applied when never moved). Older servers omit it. */
  stage?: string;
  /** How they applied: online, phone or in_person. */
  channel?: string;
}

export interface FeedItem {
  /** Present when row is linked to candidate_matches — required for dismiss. */
  match_id?: string;
  opportunity_id: string;
  apply_url?: string;
  score?: number;
  /** One-line "why this matches" from the matcher (scored matches only). */
  reason?: string;
  /** Structured fit explanation: requirements met with evidence, hard/soft gaps, why-now. */
  fit_explanation?: FitExplanation;
  starred: boolean;
  application?: ApplicationSummary;
  created_at: string;
  /** Card enrichment from matching feed join (preferred over public snapshot). */
  slug?: string;
  title?: string;
  kind?: string;
  company?: string;
  country?: string;
  region?: string;
  city?: string;
  remote?: boolean;
  posted_at?: string;
  deadline?: string;
  salary_min?: number;
  salary_max?: number;
  currency?: string;
  has_how_to_apply?: boolean;
  /** A saved or applied job that has closed; only those lists carry one. */
  ended?: boolean;
}

export interface FeedPage {
  items: FeedItem[];
  next_cursor?: string;
  /**
   * Unpaid candidates only: how many further matches exist (capped by the
   * server at free_tier.json lockedPreview). Locked matches themselves are
   * never sent, so the UI can only draw placeholders.
   */
  locked_count?: number;
}

export async function fetchOpportunities(
  opts: {
    filter?: OpportunityFilter;
    cursor?: string;
    limit?: number;
    sort?: string;
    /** 0–1 quality floor for filter=matches (server floors at 0.70). */
    minScore?: number;
  } = {}
): Promise<FeedPage> {
  const params = new URLSearchParams();
  if (opts.filter && opts.filter !== 'all') params.set('filter', opts.filter);
  if (opts.cursor) params.set('cursor', opts.cursor);
  if (opts.limit) params.set('limit', String(opts.limit));
  if (opts.sort) params.set('sort', opts.sort);
  if (opts.minScore != null && opts.minScore > 0) {
    params.set('min_score', String(opts.minScore));
  }
  const query = params.toString();
  const path = `/matching/me/opportunities${query ? `?${query}` : ''}`;
  return await authRuntime().fetch<FeedPage>(path);
}

/** Paywalled application instructions for one opportunity (auth required). */
export interface ApplyDetails {
  opportunity_id: string;
  slug: string;
  apply_url: string;
  how_to_apply?: string;
  /** The job has closed: no link and no instructions are sent. */
  ended?: boolean;
  /** True when authenticated but not on an active/trial plan. */
  locked?: boolean;
}

/**
 * GET /matching/me/opportunities/{id}/apply — returns how_to_apply only for
 * active subscribers; free/cancelled candidates get `{ locked: true }`.
 */
export async function fetchApplyDetails(idOrSlug: string): Promise<ApplyDetails> {
  return authRuntime().fetch<ApplyDetails>(
    `/matching/me/opportunities/${encodeURIComponent(idOrSlug)}/apply`
  );
}

/** The free plan's saved-jobs cap was reached (HTTP 402 saved_jobs_limit). */
export class SavedJobsLimitError extends Error {
  constructor() {
    super('saved_jobs_limit');
    this.name = 'SavedJobsLimitError';
  }
}

/** True for the matching API's 402 answer (auth-runtime puts the status in the message). */
export function isPaymentRequired(err: unknown): boolean {
  return err instanceof Error && /^API 402\b/.test(err.message);
}

export async function starOpportunity(opportunityId: string): Promise<void> {
  try {
    await authRuntime().fetch('/matching/me/saved-jobs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ opportunity_id: opportunityId }),
    });
  } catch (err) {
    if (isPaymentRequired(err)) throw new SavedJobsLimitError();
    throw err;
  }
}

export async function unstarOpportunity(opportunityId: string): Promise<void> {
  await authRuntime().fetch(`/matching/me/saved-jobs/${encodeURIComponent(opportunityId)}`, {
    method: 'DELETE',
  });
}

export async function applyToOpportunity(
  opportunityId: string,
  method: 'manual' | 'auto' = 'manual'
): Promise<{ application_id: string; status: string; applied_at: string }> {
  return await authRuntime().fetch('/matching/me/applications', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ opportunity_id: opportunityId, method }),
  });
}

export interface ApplicationStageUpdate {
  stage?: string;
  channel?: string;
  /** Only fill what the server does not have yet (moving an old local copy up). */
  if_unset?: boolean;
}

export interface ApplicationStageResult {
  opportunity_id: string;
  application_id: string;
  stage: string;
  channel?: string;
  updated: boolean;
}

/** Records where the seeker's own application stands and how they applied. */
export async function setApplicationStage(
  opportunityId: string,
  update: ApplicationStageUpdate
): Promise<ApplicationStageResult> {
  return await authRuntime().fetch(
    `/matching/me/applications/${encodeURIComponent(opportunityId)}/stage`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(update),
    }
  );
}

/** Response from POST /matching/me/matches/refresh (on-demand gap-fill). */
export interface MatchRefreshResult {
  ok: boolean;
  matches_written: number;
  opps_scanned: number;
  scored_above_min?: number;
  run_id?: string;
  min_score?: number;
  /**
   * ok | no_inventory | below_threshold | rate_limited | need_cv
   * Legacy: weekly_cap | daily_cap (map to rate_limited copy in UI)
   */
  reason?: string;
  weekly_used?: number;
  /** Legacy weekly quota; prefer invoke_limit for fair-use messaging. */
  weekly_cap?: number;
  /** Legacy daily quota. */
  daily_cap?: number;
  /** Fair-use Find-matches allowance when rate_limited. */
  invoke_limit?: number;
  /** True when free-proof entitlements were applied. */
  proof?: boolean;
}

/**
 * POST /matching/me/matches/refresh — re-run reverse-KNN gap-fill for the
 * authenticated candidate. Powers "Find matches" on the dashboard.
 *
 * Server builds a missing embedding from stored CV when possible.
 * Only true "no CV material" (409 no_embedding) is returned as a soft result;
 * system failures (5xx, embedding_unavailable) are thrown so the UI can show them.
 */
export async function refreshMyMatches(): Promise<MatchRefreshResult> {
  const paths = ['/matching/me/matches/refresh', '/matching/api/me/matches/refresh'] as const;
  let lastErr: unknown;
  for (const path of paths) {
    try {
      return await authRuntime().fetch<MatchRefreshResult>(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({}),
        timeoutMs: 60_000,
      });
    } catch (err) {
      lastErr = err;
      if (isNotFound(err)) continue;
      // Only map genuine no-CV material conflicts — never hide 5xx / embedder failures.
      if (isNoEmbeddingConflict(err)) {
        return {
          ok: false,
          matches_written: 0,
          opps_scanned: 0,
          reason: 'need_cv',
        };
      }
      throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('match refresh unavailable');
}

/** A way to see more roles, offered only when it adds matches above the floor. */
export interface MatchWidening {
  kind: 'remote' | 'onsite' | 'nearby' | 'level_below' | 'level_above' | string;
  label: string;
  /** How many more matches it would show. */
  count: number;
  /** Count is a floor ("3+"): capped for the free tier. */
  count_capped?: boolean;
  countries?: string[];
}

/** What the matches page shows when nothing fits yet. */
export interface MatchesEmptyState {
  empty: boolean;
  alerts: { email: boolean; delay_hours: number };
  suggestions: MatchWidening[];
  /** Location nudge in force (ISO-2): offered with a Reset. */
  avoid_countries?: string[];
}

export async function fetchMatchesEmptyState(): Promise<MatchesEmptyState> {
  return authRuntime().fetch<MatchesEmptyState>('/matching/me/matches/empty-state', {
    method: 'GET',
  });
}

/** Applies one offered widening to the seeker's preferences and re-matches. */
export async function widenMatches(
  kind: string
): Promise<{ ok: boolean; kind: string; reason?: string }> {
  return authRuntime().fetch('/matching/me/matches/widen', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ kind }),
    timeoutMs: 60_000,
  });
}

/** 409 no_embedding — user must upload a CV. Other 409s and all 5xx rethrow. */
function isNoEmbeddingConflict(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const status =
    err && typeof err === 'object' && 'status' in err
      ? Number((err as { status: unknown }).status)
      : 0;
  const msg = err instanceof Error ? err.message : String(err);
  // Prefer problem title/detail when auth-runtime embeds the body.
  if (/no_embedding/i.test(msg)) return true;
  if (status === 409 || code === 'API_CONFLICT' || /409|conflict/i.test(msg)) {
    // Generic 409 without no_embedding is unexpected — do not soft-map.
    return /no_embedding|no CV embedding|upload a CV/i.test(msg);
  }
  return false;
}

/** POST /matching/me/matches/{match_id}/dismiss — hide weak fits from feed/digests. */
export async function dismissMatch(matchId: string): Promise<void> {
  try {
    await authRuntime().fetch(`/matching/me/matches/${encodeURIComponent(matchId)}/dismiss`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
  } catch (err) {
    if (!isNotFound(err)) throw err;
    await authRuntime().fetch(`/matching/api/me/matches/${encodeURIComponent(matchId)}/dismiss`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    });
  }
}

function isNotFound(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = err instanceof Error ? err.message : String(err);
  return code === 'API_NOT_FOUND' || /404|not found/i.test(msg);
}

// ΓöÇΓöÇ helpers ΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇΓöÇ

function getCandidatesOrigin(): string {
  // runtime.fetch uses apiBaseUrl; for public endpoints we bypass
  // the runtime entirely and hit the same origin directly.
  // Avoids a circular import to @/utils/config by reading directly.
  const el =
    typeof document !== 'undefined'
      ? document.querySelector<HTMLMetaElement>('meta[name="site-params"]')
      : null;
  if (el) {
    try {
      const d = JSON.parse(el.content) as { candidatesAPIURL?: string };
      if (d.candidatesAPIURL) return d.candidatesAPIURL.replace(/\/$/, '');
    } catch {
      /* fall through */
    }
  }
  return 'https://api.stawi.org';
}

/** GET /me/matches/summary: counts only, never the jobs. */
export interface MatchSummary {
  paid: boolean;
  /** Current matches at or above the shortlist floor. */
  matches: number;
  /** Of those, the strong ones (at or above the alert floor). */
  strong: number;
}

/**
 * How many matches (and strong ones) background matching holds for the
 * seeker. Null when the endpoint is not deployed (404) or the call fails:
 * the free dashboard then shows no number rather than a guess.
 */
export async function fetchMatchSummary(): Promise<MatchSummary | null> {
  try {
    const s = await authRuntime().fetch<MatchSummary>('/matching/me/matches/summary');
    if (typeof s?.strong !== 'number' || typeof s?.matches !== 'number') return null;
    return s;
  } catch {
    return null;
  }
}
