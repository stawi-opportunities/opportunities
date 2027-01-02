import type { Page, Route } from '@playwright/test';
import { API, ISSUER, mockBackends } from './mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, NOW } from '../fixtures/data.mjs';
import FREE from '../../data/free_tier.json' with { type: 'json' };
import { readFileSync } from 'node:fs';

/** A small real JPEG served for every portfolio photo URL. */
export const WORK_PHOTO = readFileSync(new URL('../fixtures/work-photo.jpg', import.meta.url));

export interface PortfolioState {
  photos: { id: string; caption: string; width: number; height: number }[];
  work: { title: string; where: string; when: string; description: string }[];
  links: { url: string; label: string }[];
  /** Make the next photo upload fail with this status and problem body. */
  uploadError?: { status: number; body: Record<string, unknown> };
  /** Photo URL fetches answer 403 (an expired signature) this many times. */
  expiredFetches?: number;
}

/**
 * Hermetic signed-in candidate. Sign-in runs the app's real OIDC code + PKCE
 * flow end to end: /login/ → the stub issuer's /oauth2/auth redirects back
 * to /auth/callback/ with a code, the stub token endpoint answers, and the
 * auth runtime stores its session exactly as in production. The candidate
 * API (/matching/*) answers from the state below, which tests can inspect
 * (what was posted) and change (e.g. make checkout fail).
 */
export interface CandidateState {
  /** 'paused': a monthly plan whose month ended unrenewed (free tier, plan kept). */
  /** 'suspended': a monthly plan on hold while a card dispute is open (free tier; billing still renews it). */
  subscription: 'none' | 'active' | 'paused' | 'suspended' | 'cancelled';
  plan: string | null;
  /** Ranked matches returned by GET /matching/me/opportunities?filter=matches. */
  matches: unknown[];
  saved: unknown[];
  cvPresent: boolean;
  draft: { step: 1 | 2 | 3; fields: Record<string, unknown>; messages: unknown[] };
  /** POST bodies by path, for assertions. */
  posts: Record<string, unknown[]>;
  /** Next checkout response: a redirect URL, or an HTTP error. */
  checkout: { redirect_url?: string; status?: number; error?: string; amount_minor?: number; currency?: string };
  /** Days left on the current one-month pass (paid users). */
  passDaysLeft?: number;
  /** Serve the pre-PR 259 shape (renews_at) instead of access_until. */
  legacyPassShape?: boolean;
  /** The holder turned the renewal reminders off. */
  remindersOff?: boolean;
  /**
   * PR 260 async sectioning: PUT /me/cv answers "processing" and GET /me/cv
   * stays processing until readyAfterMs after the upload, then reports `outcome`.
   */
  cvAsync?: { readyAfterMs: number; outcome: 'done' | 'failed'; gap?: boolean; startedAt?: number };
  /** profile_fields a synchronous PUT /me/cv answers with (what the CV reading found). */
  cvUploadProfileFields?: Record<string, unknown>;
  /** Make the next PUT /me/cv fail with this status and problem body. */
  cvUploadError?: { status: number; body: Record<string, unknown> };
  /**
   * The latest CV's fixes, served by GET /me/cv/fixes with the free-plan
   * limit applied as the matching API does. Undefined: not deployed (404).
   */
  cvFixes?: { cv_version: number; fixes: Record<string, unknown>[]; pendingReads?: number };
  /**
   * Match feedback votes by listing id. Undefined: the endpoint is not
   * deployed (404, as before the backend ships), so the UI must hide it.
   */
  feedback?: Record<string, { vote: string; reason?: string; reason_text?: string }>;
  /** Location nudge in force (with `feedback`): ISO-2 countries. */
  nudge?: string[];
  /**
   * GET /me/notifications body; a PUT merges into it (as the matching API
   * saves it). Default empty.
   */
  notifications?: Record<string, unknown>;
  /**
   * GET /me/employer-discovery body; a PUT sets it. Default: not
   * discoverable. `discoveryFails`: answer the PUT with a 502;
   * `discoveryNoProfile`: with a 404 (no profile yet), as the API does.
   */
  discovery?: { discoverable: boolean; since?: string };
  discoveryFails?: boolean;
  discoveryNoProfile?: boolean;
  /**
   * GET /me/matches/summary counts. Undefined: counted from `matches`
   * (strong = score >= 0.85). null: the endpoint is not deployed (404).
   */
  matchSummary?: { matches: number; strong: number } | null;
  /** GET /me/profile-fields body (saved preferences); default empty. */
  profileFields?: Record<string, unknown>;
  /**
   * GET /me/subscription `onboarding` (the server's onboarding verdict).
   * Undefined: an older backend that does not send it. POST
   * /candidates/onboard with a job and a country marks it complete.
   */
  onboarding?: { complete: boolean; missing: string[] };
  /** Answer this many GET /me/subscription calls with a 503 first. */
  subscriptionFailures?: number;
  /**
   * "My work" portfolio. Undefined: the endpoint is not deployed (404, as
   * before the backend ships), so the UI must hide the tab.
   */
  portfolio?: PortfolioState;
  /**
   * Rows for GET /me/opportunities?filter=applied (default: the matches).
   * PUT /me/applications/{id}/stage updates their `application`.
   */
  applied?: unknown[];
  /** Unified Stawi CV tracker rows served by GET /me/applications. */
  tracker?: Record<string, unknown>[];
  /** Answer PUT /me/applications/{id}/stage with this status instead. */
  stageError?: number;
  /** Make DELETE /me fail with this status and problem body. */
  deleteError?: { status: number; body: Record<string, unknown> };
  /** Set once DELETE /me succeeded. */
  deleted?: boolean;
  /** Token roles (e.g. ['admin']); a seeker has none. */
  roles?: string[];
}

const DAY = 24 * 60 * 60 * 1000;
const iso = (ms: number) => new Date(ms).toISOString();

/** N ranked match rows with distinct, recognisable titles. */
export function makeMatches(n: number): unknown[] {
  return Array.from({ length: n }, (_, i) => {
    const base = JOBS[i % JOBS.length];
    return {
      match_id: `m-${i}`,
      opportunity_id: `opp-${i}`,
      slug: base.slug,
      title: `Match ${String(i + 1).padStart(2, '0')}: ${base.title.slice(0, 40)}`,
      kind: 'job',
      company: base.company,
      country: base.country,
      city: 'Nairobi',
      score: 0.95 - i * 0.01,
      reason: `Matches your experience as ${base.title} · Nairobi, Kenya`,
      starred: false,
      created_at: iso(NOW - i * 3600_000),
      posted_at: iso(NOW - 2 * DAY),
      deadline: iso(NOW + 20 * DAY),
      apply_url: 'https://www.brightermonday.co.ke/listings/x',
    };
  });
}

export function candidateState(over: Partial<CandidateState> = {}): CandidateState {
  return {
    subscription: 'none',
    plan: null,
    matches: makeMatches(12),
    saved: [],
    cvPresent: true,
    draft: {
      step: 2,
      fields: { target_job_title: 'Registered nurse', country: 'KE', preferred_countries: ['KE'] },
      messages: [],
    },
    posts: {},
    checkout: { redirect_url: 'https://pay.example.test/checkout/abc' },
    ...over,
  };
}

const DISCOVERY = {
  issuer: ISSUER,
  authorization_endpoint: `${ISSUER}/oauth2/auth`,
  token_endpoint: `${ISSUER}/oauth2/token`,
  jwks_uri: `${ISSUER}/.well-known/jwks.json`,
  end_session_endpoint: `${ISSUER}/oauth2/sessions/logout`,
  response_types_supported: ['code'],
  code_challenge_methods_supported: ['S256'],
};

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET, POST, PUT, DELETE, OPTIONS',
    'access-control-expose-headers': '*',
  };
}

function jwt(claims: Record<string, unknown>): string {
  const b64 = (o: unknown) => Buffer.from(JSON.stringify(o)).toString('base64url');
  return `${b64({ alg: 'none', typ: 'JWT' })}.${b64(claims)}.`;
}

function tokens(roles: string[] = [], now = Math.floor(Date.now() / 1000)) {
  const exp = Math.floor(NOW / 1000) + 3600 * 24 * 365 * 5;
  // Issued for a login that just happened (as after a fresh sign-in), so a
  // step-up sign-in (reauthenticate) is accepted. `now` is the browser's
  // clock, which tests may fix (page.clock), so the login age the auth
  // runtime works out matches what the page sees.
  return {
    // Real access tokens name the partition they were issued for.
    access_token: jwt({
      sub: 'cand-1',
      exp,
      iat: now,
      auth_time: now,
      partition_id: 'd7gi6lkpf2t67dlsqreg',
      ...(roles.length ? { roles } : {}),
    }),
    refresh_token: 'refresh-fixture',
    id_token: jwt({ iss: ISSUER, sub: 'cand-1', email: 'amina@example.test', name: 'Amina W', exp }),
    token_type: 'Bearer',
    expires_in: 3600,
  };
}

async function body(route: Route): Promise<unknown> {
  const raw = route.request().postData();
  if (!raw) return null;
  try {
    return JSON.parse(raw);
  } catch {
    return raw.length > 200 ? `${raw.slice(0, 200)}…` : raw;
  }
}

async function candidateApi(route: Route, s: CandidateState) {
  const req = route.request();
  const url = new URL(req.url());
  const method = req.method();
  const path = url.pathname.replace(/^\/matching(\/api)?/, '');
  const json = (status: number, data: unknown) => route.fulfill({ status, headers: cors(), json: data });
  if (method === 'OPTIONS') return route.fulfill({ status: 204, headers: cors() });
  if (method !== 'GET') (s.posts[path] ??= []).push(await body(route));

  if (path === '/me/matches/empty-state') {
    return json(200, {
      empty: s.matches.length === 0,
      alerts: { email: true, delay_hours: paid(s) ? 0 : FREE.alertDelayHours },
      suggestions: [],
      avoid_countries: s.nudge ?? [],
    });
  }
  if (path === '/me/matches/summary') {
    if (s.matchSummary === null) return route.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
    const counts = s.matchSummary ?? {
      matches: s.matches.length,
      strong: s.matches.filter((m) => ((m as { score?: number }).score ?? 0) >= 0.85).length,
    };
    return json(200, { paid: paid(s), ...counts });
  }
  if (path === '/me/subscription') {
    if ((s.subscriptionFailures ?? 0) > 0) {
      s.subscriptionFailures! -= 1;
      return json(503, { error: 'unavailable' });
    }
    return json(200, {
      ...(s.onboarding ? { onboarding: s.onboarding } : {}),
      plan: s.plan,
      status: s.subscription,
      queued_matches: s.matches.length,
      delivered_this_week: 0,
      [s.legacyPassShape ? 'renews_at' : 'access_until']: iso(NOW + (s.passDaysLeft ?? 30) * DAY),
      cancel_at_period_end: s.remindersOff ?? false,
      // As the matching API reports a plan on hold during a card dispute:
      // a monthly subscription that renews until its renewal is cancelled.
      ...(s.subscription === 'suspended'
        ? {
            kind: 'subscription',
            renews: !s.remindersOff,
            ...(s.remindersOff ? {} : { next_charge_at: iso(NOW + (s.passDaysLeft ?? 30) * DAY) }),
          }
        : {}),
    });
  }
  if (path === '/me/opportunities') {
    const filter = url.searchParams.get('filter');
    const limit = Number(url.searchParams.get('limit') || 20);
    const rows =
      filter === 'starred'
        ? s.saved
        : filter === 'matches'
          ? s.matches
          : filter === 'applied' && s.applied
            ? s.applied
            : [...s.matches];
    if (!paid(s)) {
      // As the matching API does for unpaid candidates: only the unlocked
      // matches, no score or apply URL, the fit reason only on unlocked
      // matches, and a capped locked_count.
      const unlocked = new Set(s.matches.slice(0, FREE.visibleMatches).map((m) => (m as { opportunity_id: string }).opportunity_id));
      const keep = rows
        .filter((r) => filter === 'starred' || unlocked.has((r as { opportunity_id: string }).opportunity_id))
        .map((r) => {
          const id = (r as { opportunity_id: string }).opportunity_id;
          const allowed = unlocked.has(id);
          return {
            ...(r as object),
            score: undefined,
            apply_url: undefined,
            ...(allowed ? {} : { match_id: undefined, reason: undefined, fit_explanation: undefined }),
          };
        });
      const lockedCount = Math.min(Math.max(0, s.matches.length - FREE.visibleMatches), FREE.lockedPreview);
      return json(200, { items: keep, locked_count: filter === 'starred' ? undefined : lockedCount });
    }
    return json(200, { items: rows.slice(0, limit), next_cursor: rows.length > limit ? 'c2' : undefined });
  }
  if (path === '/me/cv/fixes') {
    if (!s.cvFixes) return route.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
    if (s.cvFixes.pendingReads) {
      // The latest CV is still being checked: no fixes yet.
      s.cvFixes.pendingReads -= 1;
      return json(200, { present: false, pending: true, paid: paid(s), cv_version: 0, total: 0, locked_count: 0, fixes: [] });
    }
    // As the matching API does: without an active plan only the first fix
    // is sent, the rest are counted.
    const all = s.cvPresent ? s.cvFixes.fixes : [];
    const shown = paid(s) ? all : all.slice(0, 1);
    return json(200, {
      present: all.length > 0,
      paid: paid(s),
      cv_version: s.cvFixes.cv_version,
      total: all.length,
      locked_count: all.length - shown.length,
      fixes: shown,
    });
  }
  if (path === '/me/cv' && method === 'GET') {
    if (!s.cvPresent) return json(200, { ok: true, present: false });
    const base = { ok: true, present: true, placement_ready: true, cv_length: 1200, structure_job_id: 'job-1' };
    if (!s.cvAsync) return json(200, base);
    // Processing until readyAfterMs after the upload (or after the first
    // read, for a read already running when the page opens): every
    // component that reads /me/cv sees the same state, however often.
    s.cvAsync.startedAt ??= Date.now();
    if (Date.now() - s.cvAsync.startedAt < s.cvAsync.readyAfterMs) {
      // A transient answer without structure_status mid-poll (e.g. an older replica).
      if (s.cvAsync.gap) return json(200, base);
      return json(200, { ...base, structure_status: 'processing', fully_processed: false, filled_fields: [] });
    }
    if (s.cvAsync.outcome === 'failed') {
      return json(200, { ...base, structure_status: 'failed', structure_error: 'structure_failed', fully_processed: false, filled_fields: [] });
    }
    return json(200, {
      ...base,
      structure_status: 'done',
      fully_processed: true,
      filled_fields: ['about', 'skills'],
      profile_fields: { name: 'Amina Wanjiru', bio: 'Nurse with eight years on surgical wards.', skills: ['Triage', 'Wound care'] },
    });
  }
  if (path === '/me/cv') {
    if (s.cvUploadError) {
      const e = s.cvUploadError;
      s.cvUploadError = undefined;
      return json(e.status, e.body);
    }
    s.cvPresent = true;
    if (s.cvAsync) {
      s.cvAsync.startedAt = Date.now();
      return json(202, { ok: true, cv_length: 1200, structure_status: 'processing', structure_job_id: 'job-1', fully_processed: false });
    }
    return json(200, {
      ok: true,
      cv_length: 1200,
      fully_processed: true,
      ...(s.cvUploadProfileFields ? { profile_fields: s.cvUploadProfileFields } : {}),
    });
  }
  if (path === '/me/onboarding' && method === 'GET') return json(200, s.draft);
  if (path === '/me/onboarding') {
    const b = (s.posts[path]?.at(-1) ?? {}) as Partial<CandidateState['draft']>;
    s.draft = { ...s.draft, ...b, fields: { ...s.draft.fields, ...(b.fields ?? {}) } };
    return json(200, { ok: true });
  }
  if (path === '/candidates/onboard') {
    const b = (s.posts[path]?.at(-1) ?? {}) as { target_job_title?: string; job_types?: string[]; country?: string };
    if (s.onboarding && (b.target_job_title || b.job_types?.length) && b.country) {
      s.onboarding = { complete: true, missing: [] };
    }
    return json(200, { id: 'cand-1', profile_id: 'p-1' });
  }
  if (path === '/me/matches/refresh') return json(200, { ok: true, matches_written: 0, opps_scanned: 10, reason: 'below_threshold' });
  if (path === '/billing/cancel' && method === 'POST') {
    if (s.subscription === 'paused') {
      // A paused plan ends now: free plan, a new one can be bought.
      s.subscription = 'none';
      s.plan = null;
      return json(200, { success: true, effective_date: '', access_until: '' });
    }
    s.remindersOff = true;
    const until = iso(NOW + (s.passDaysLeft ?? 30) * DAY);
    return json(200, s.legacyPassShape ? { success: true, effective_date: until } : { success: true, effective_date: until, access_until: until });
  }
  if (path === '/billing/renew' && method === 'POST') {
    if (s.subscription !== 'paused') return json(409, { code: 'not_paused', detail: 'you have no paused plan to renew' });
    return json(200, { status: 'redirect', prompt_id: 'pr-renew', redirect_url: s.checkout.redirect_url });
  }
  if (path === '/billing/checkout' && method === 'POST') {
    if (s.subscription === 'paused') {
      return json(409, { code: 'plan_paused', detail: 'your plan is paused; renew it from your dashboard to continue' });
    }
    if (s.subscription === 'suspended') {
      return json(409, { code: 'plan_suspended', detail: 'your plan is on hold while a card dispute on your payment is open' });
    }
    // PR 259: a pass holder can only buy the next month in its last 7 days.
    if (paid(s) && (s.passDaysLeft ?? 30) > 7) {
      return json(409, { code: 'already_subscribed', detail: 'your pass is active; buy the next month in the last week of this one' });
    }
    if (s.checkout.status && s.checkout.status >= 400) {
      return json(s.checkout.status, { error: s.checkout.error ?? 'checkout unavailable' });
    }
    return json(200, {
      prompt_id: 'pr-1',
      status: 'pending',
      redirect_url: s.checkout.redirect_url,
      amount_minor: s.checkout.amount_minor,
      currency: s.checkout.currency,
    });
  }
  if (path === '/me/saved-jobs' && method === 'POST') {
    if (!paid(s) && s.saved.length >= FREE.savedJobsLimit) {
      return json(402, {
        type: 'saved_jobs_limit',
        title: `the free plan saves up to ${FREE.savedJobsLimit} jobs; remove one or upgrade to save more`,
        status: 402,
      });
    }
    const id = ((s.posts[path]?.at(-1) ?? {}) as { opportunity_id?: string }).opportunity_id;
    const m = s.matches.find((x) => (x as { opportunity_id: string }).opportunity_id === id);
    if (m) s.saved.push({ ...(m as object), starred: true });
    return json(200, { ok: true });
  }
  if (path.startsWith('/me/saved-jobs')) return json(200, { ok: true });
  if (path === '/me/location-nudge') {
    if (!s.feedback) return route.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
    if (method === 'DELETE') {
      s.nudge = [];
      return json(200, { countries: [], rematched: true });
    }
    return json(200, { countries: s.nudge ?? [] });
  }
  if (path === '/me/match-feedback' || path.startsWith('/me/match-feedback/')) {
    if (!s.feedback) return route.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
    const votes = s.feedback;
    if (path === '/me/match-feedback' && method === 'GET') {
      const ids = (url.searchParams.get('ids') ?? '').split(',').filter(Boolean);
      const items: Record<string, unknown> = {};
      for (const id of ids) if (votes[id]) items[id] = { opportunity_id: id, ...votes[id] };
      return json(200, { items });
    }
    const id = decodeURIComponent(path.slice('/me/match-feedback/'.length));
    if (method === 'DELETE') {
      delete votes[id];
      return json(200, { avoid_countries: [], avoid_changed: false });
    }
    if (method === 'PUT') {
      const b = (s.posts[path]?.at(-1) ?? {}) as { vote: string; reason?: string; reason_text?: string };
      votes[id] = { vote: b.vote, reason: b.reason ?? '', reason_text: b.reason_text ?? '' };
      const wrongLoc = Object.values(votes).filter((v) => v.vote === 'not_for_me' && v.reason === 'wrong_location').length;
      const before = s.nudge ?? [];
      s.nudge = wrongLoc >= 2 ? ['DE'] : [];
      return json(200, {
        feedback: { opportunity_id: id, ...votes[id], updated_at: iso(NOW) },
        avoid_countries: s.nudge,
        avoid_changed: before.join() !== s.nudge.join(),
      });
    }
  }
  if (path === '/me/portfolio' || path.startsWith('/me/portfolio/') || path.startsWith('/portfolio/photos/')) {
    return portfolioApi(route, s, path, method);
  }
  if (path === '/me/applications' && method === 'GET') {
    return json(200, { items: s.tracker ?? [] });
  }
  if (path === '/me/applications/external' && method === 'POST') {
    const b = (s.posts[path]?.at(-1) ?? {}) as Record<string, unknown>;
    const confirmed = b.confirmed === true || b.submitted === true;
    const id = `ext-${(s.tracker?.length ?? 0) + 1}`;
    const item: Record<string, unknown> = {
      application_id: id,
      opportunity_id: String(b.opportunity_id ?? `external:${id}`),
      source: 'external',
      source_label: 'External',
      job_title: String(b.job_title ?? 'External job'),
      employer: String(b.employer ?? ''),
      job_url: String(b.job_url ?? ''),
      job_source: String(b.job_source ?? ''),
      stage: confirmed ? String(b.stage ?? 'applied') : '',
      submission_confirmed: confirmed,
      submission_state: confirmed ? 'confirmed' : 'opened',
      ...(confirmed ? { applied_at: iso(NOW), confirmed_at: iso(NOW) } : {}),
      opened_at: iso(NOW),
      last_update_at: iso(NOW),
      provenance: confirmed ? 'candidate' : 'opened',
      ...(confirmed ? { stage_provenance: 'candidate' } : {}),
    };
    const existing = (s.tracker ?? []).find((x) => x.opportunity_id === item.opportunity_id);
    if (existing) return json(200, existing);
    s.tracker = [...(s.tracker ?? []), item];
    return json(201, item);
  }
  const confirmPath = /^\/me\/applications\/([^/]+)\/confirm$/.exec(path);
  if (confirmPath && method === 'POST') {
    const id = decodeURIComponent(confirmPath[1]);
    const item = (s.tracker ?? []).find((x) => x.application_id === id);
    if (!item) return json(404, { type: 'about:blank', title: 'application_not_found', status: 404 });
    item.submission_confirmed = true;
    item.submission_state = 'confirmed';
    item.stage = item.stage || 'applied';
    item.applied_at = iso(NOW);
    item.confirmed_at = iso(NOW);
    item.last_update_at = iso(NOW);
    item.provenance = 'candidate';
    item.stage_provenance = 'candidate';
    return json(200, item);
  }
  if (/^\/me\/applications\/[^/]+\/notes(?:\/[^/]+)?$/.test(path)) return json(200, {});
  if (/^\/me\/applications\/[^/]+\/reminders(?:\/[^/]+)?$/.test(path)) return json(200, {});
  const trackerDetail = /^\/me\/applications\/([^/]+)$/.exec(path);
  if (trackerDetail && method === 'GET') {
    const id = decodeURIComponent(trackerDetail[1]);
    const item = (s.tracker ?? []).find((x) => x.application_id === id);
    if (!item) return json(404, { type: 'about:blank', title: 'application_not_found', status: 404 });
    return json(200, { application: item, events: [], notes: [], reminders: [] });
  }
  if (trackerDetail && method === 'PATCH') {
    if (s.stageError) return json(s.stageError, { error: 'unavailable' });
    const id = decodeURIComponent(trackerDetail[1]);
    const item = (s.tracker ?? []).find((x) => x.application_id === id);
    if (!item) return json(404, { type: 'about:blank', title: 'application_not_found', status: 404 });
    const b = (s.posts[path]?.at(-1) ?? {}) as Record<string, unknown>;
    if (b.confirm_submitted) {
      item.submission_confirmed = true;
      item.submission_state = 'confirmed';
      item.stage = item.stage || 'applied';
      item.applied_at = iso(NOW);
      item.confirmed_at = iso(NOW);
    }
    if (typeof b.stage === 'string') item.stage = b.stage;
    if (typeof b.channel === 'string') item.channel = b.channel;
    if (typeof b.job_title === 'string') item.job_title = b.job_title;
    if (typeof b.employer === 'string') item.employer = b.employer;
    if (typeof b.job_url === 'string') item.job_url = b.job_url;
    if (typeof b.job_source === 'string') item.job_source = b.job_source;
    item.provenance = item.source === 'stawi_hire' ? 'candidate_update' : 'candidate';
    item.stage_provenance = item.provenance;
    item.last_update_at = iso(NOW);
    return json(200, item);
  }
  const stagePath = /^\/me\/applications\/([^/]+)\/stage$/.exec(path);
  if (stagePath && method === 'PUT') {
    if (s.stageError) return json(s.stageError, { error: 'unavailable' });
    const id = decodeURIComponent(stagePath[1]);
    const row = (s.applied ?? []).find((r) => (r as { opportunity_id: string }).opportunity_id === id) as
      | { application?: { stage?: string; channel?: string } }
      | undefined;
    if (!row?.application) return json(404, { type: 'about:blank', title: 'application_not_found', status: 404 });
    const b = (s.posts[path]?.at(-1) ?? {}) as { stage?: string; channel?: string; if_unset?: boolean };
    const app = row.application;
    const before = { ...app };
    // A row without `stage` is one the seeker never moved (unset).
    if (b.stage && (!b.if_unset || !app.stage)) app.stage = b.stage;
    if (b.channel && (!b.if_unset || !app.channel)) app.channel = b.channel;
    const tracked = (s.tracker ?? []).find((x) => x.opportunity_id === id);
    if (tracked) {
      if (b.stage && (!b.if_unset || !tracked.stage)) tracked.stage = b.stage === 'rejected' ? 'not_selected' : b.stage;
      if (b.channel && (!b.if_unset || !tracked.channel)) tracked.channel = b.channel;
    }
    return json(200, {
      opportunity_id: id,
      application_id: `app-${id}`,
      stage: app.stage ?? 'applied',
      channel: app.channel,
      updated: app.stage !== before.stage || app.channel !== before.channel,
    });
  }
  if (path === '/me/employer-discovery') {
    if (method === 'PUT') {
      if (s.discoveryFails) return json(502, { title: 'could not save the preference' });
      if (s.discoveryNoProfile) return json(404, { title: 'create your profile first', status: 404 });
      const b = (s.posts[path]?.at(-1) ?? {}) as { discoverable?: boolean };
      s.discovery = b.discoverable
        ? { discoverable: true, since: s.discovery?.since ?? iso(NOW) }
        : { discoverable: false };
    }
    return json(200, s.discovery ?? { discoverable: false });
  }
  if (path === '/me' && method === 'DELETE') {
    if (s.deleteError) {
      return route.fulfill({
        status: s.deleteError.status,
        headers: { ...cors(), 'content-type': 'application/problem+json' },
        body: JSON.stringify(s.deleteError.body),
      });
    }
    s.deleted = true;
    return json(200, { deleted: true, removed: { candidate_profiles: 1 }, kept: [] });
  }
  if (path === '/me/export-data' && method === 'POST') {
    return route.fulfill({
      status: 200,
      headers: { ...cors(), 'content-disposition': 'attachment; filename="stawi-cv-my-data-2026-12-09.json"' },
      json: {
        exported_at: '2026-12-09T10:00:00Z',
        profile: { name: 'Amina W', current_title: 'Registered nurse' },
        saved_jobs: [{ opportunity_id: 'opp-1', title: 'Night nurse' }],
        portfolio: s.portfolio ?? null,
      },
    });
  }
  if (path === '/me/profile-fields') return json(200, s.profileFields ?? {});
  if (path === '/me/hire-story-consent') {
    return json(200, {
      consent_version: 'hire-story-v1',
      consent_text: 'I agree that Stawi CV may publish a short factual hire story using only the details I chose.',
      allowed_fields: ['job_title', 'employer'],
      display_modes: ['anonymous', 'initials', 'first_name'],
      outcomes: [],
    });
  }
  if (path === '/me/notifications') {
    if (method === 'PUT') {
      const b = (s.posts[path]?.at(-1) ?? {}) as Record<string, unknown>;
      const chosen = 'whatsapp' in b || !!s.notifications?.channels_chosen;
      s.notifications = { ...(s.notifications ?? {}), ...b, channels_chosen: chosen };
      return json(200, { ok: true, ...s.notifications });
    }
    return json(200, s.notifications ?? {});
  }
  if (path.startsWith('/billing/')) return json(200, { items: [] });
  return json(200, {});
}

/**
 * Routes the candidate API and the stub issuer for this context, then signs
 * in through /login/ and lands on `next`. Returns the live state.
 */
export async function signIn(
  page: Page,
  state: CandidateState = candidateState(),
  next = '/dashboard/',
  /** Path the app lands on, when it is not `next` (e.g. the onboarding gate). */
  landing = next,
  /** More routes (e.g. a mocked ATS), installed before the first page loads. */
  extraRoutes?: (page: Page) => Promise<void>
): Promise<CandidateState> {
  await mockBackends(page);
  // Registered after mockBackends, so these routes win (Playwright runs the
  // most recently registered matching route first).
  await routeSession(page, state);
  if (extraRoutes) await extraRoutes(page);
  await page.goto(`/login/?next=${encodeURIComponent(next)}`);
  // The login page swaps its URL to the return path (replaceState) just
  // before it leaves for the IdP, so the destination URL appears before the
  // sign-in has happened. Wait for the OIDC callback first, then for the
  // destination it sends the browser to, fully loaded.
  await page.waitForURL((u) => u.pathname === '/auth/callback/', { timeout: 20_000 });
  await page.waitForURL((u) => u.pathname === landing.split(/[?#]/)[0], { timeout: 20_000, waitUntil: 'load' });
  return state;
}

export async function routeSession(page: Page, state: CandidateState) {
  await page.route(
    (url) => url.origin === ISSUER || (url.origin === API && url.pathname.startsWith('/matching')),
    async (route) => {
      const url = new URL(route.request().url());
      if (url.origin === API) return candidateApi(route, state);
      if (route.request().method() === 'OPTIONS') return route.fulfill({ status: 204, headers: cors() });
      if (url.pathname === '/.well-known/openid-configuration') {
        return route.fulfill({ status: 200, headers: cors(), json: DISCOVERY });
      }
      if (url.pathname === '/oauth2/auth') {
        const back = new URL(url.searchParams.get('redirect_uri')!);
        back.searchParams.set('code', 'code-fixture');
        back.searchParams.set('state', url.searchParams.get('state')!);
        return route.fulfill({ status: 302, headers: { location: back.toString() } });
      }
      if (url.pathname === '/oauth2/sessions/logout') {
        const back = url.searchParams.get('post_logout_redirect_uri') ?? '/';
        return route.fulfill({ status: 302, headers: { location: back } });
      }
      if (url.pathname === '/oauth2/token') {
        const now = await page
          .evaluate(() => Math.floor(Date.now() / 1000))
          .catch(() => undefined);
        return route.fulfill({ status: 200, headers: cors(), json: tokens(state.roles, now) });
      }
      return route.fulfill({ status: 200, headers: cors(), json: {} });
    }
  );
}

let photoSeq = 0;

/** The matching portfolio routes (apps/matching, design 2026-12-03), from state. */
async function portfolioApi(route: Route, s: CandidateState, path: string, method: string) {
  const json = (status: number, data: unknown) => route.fulfill({ status, headers: cors(), json: data });
  const p = s.portfolio;
  if (!p) return route.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
  // A fresh signature on every read, as the server signs per response.
  const sig = String(++photoSeq).padStart(32, '0');
  const signed = (id: string, variant: string) => `${API}/matching/portfolio/photos/${id}/${variant}?exp=9999999999&sig=${sig}`;
  const photoOut = (x: PortfolioState['photos'][number]) => ({ ...x, url: signed(x.id, 'full'), thumb_url: signed(x.id, 'thumb') });
  const view = () => ({
    photos: p.photos.map(photoOut),
    work: p.work.map((w, i) => ({ id: `w${i}`, ...w })),
    links: p.links.map((l, i) => ({ id: `l${i}`, ...l })),
    limits: {
      max_photos: 12, max_work: 20, max_links: 10, max_photo_bytes: 5 * 1024 * 1024,
      caption_max: 140, title_max: 100, where_max: 100, when_max: 40, description_max: 600, url_max: 500, label_max: 80,
    },
  });
  if (path.startsWith('/portfolio/photos/')) {
    if ((p.expiredFetches ?? 0) > 0) {
      p.expiredFetches! -= 1;
      return route.fulfill({ status: 403, headers: cors(), body: 'expired' });
    }
    const id = path.split('/')[3];
    if (!p.photos.some((x) => x.id === id)) return route.fulfill({ status: 404, headers: cors(), body: 'gone' });
    return route.fulfill({ status: 200, headers: { ...cors(), 'content-type': 'image/jpeg' }, body: WORK_PHOTO });
  }
  if (path === '/me/portfolio' && method === 'GET') return json(200, view());
  if (path === '/me/portfolio' && method === 'PUT') {
    const b = (s.posts[path]?.at(-1) ?? {}) as { photos?: { id: string; caption: string }[]; work?: PortfolioState['work']; links?: PortfolioState['links'] };
    for (const l of b.links ?? []) {
      if (!/^https?:\/\//i.test(l.url)) return json(400, { title: 'invalid_link', code: 'invalid_link', status: 400 });
    }
    const listed = (b.photos ?? []).map((x) => {
      const ph = p.photos.find((y) => y.id === x.id);
      return ph ? { ...ph, caption: x.caption } : null;
    });
    if (listed.includes(null)) return json(400, { title: 'unknown_photo', code: 'unknown_photo', status: 400 });
    const ids = new Set((b.photos ?? []).map((x) => x.id));
    p.photos = [...(listed as PortfolioState['photos']), ...p.photos.filter((x) => !ids.has(x.id))];
    p.work = b.work ?? [];
    p.links = b.links ?? [];
    return json(200, view());
  }
  if (path === '/me/portfolio/photos' && method === 'PUT') {
    if (p.uploadError) {
      const e = p.uploadError;
      p.uploadError = undefined;
      return json(e.status, e.body);
    }
    if (p.photos.length >= 12) return json(422, { title: 'photo_limit', code: 'photo_limit', status: 422 });
    const ph = { id: `ph-${++photoSeq}`, caption: '', width: 320, height: 240 };
    p.photos.push(ph);
    return json(201, { photo: photoOut(ph) });
  }
  if (path.startsWith('/me/portfolio/photos/') && method === 'DELETE') {
    const id = decodeURIComponent(path.slice('/me/portfolio/photos/'.length));
    p.photos = p.photos.filter((x) => x.id !== id);
    return route.fulfill({ status: 204, headers: cors() });
  }
  return json(405, { title: 'method_not_allowed' });
}

function paid(s: CandidateState): boolean {
  return s.subscription === 'active';
}
