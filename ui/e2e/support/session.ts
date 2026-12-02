import type { Page, Route } from '@playwright/test';
import { API, ISSUER, mockBackends } from './mock';
// @ts-ignore -- plain ESM fixture module
import { JOBS, NOW } from '../fixtures/data.mjs';
import FREE from '../../data/free_tier.json' with { type: 'json' };

/**
 * Hermetic signed-in candidate. Sign-in runs the app's real OIDC code + PKCE
 * flow end to end: /login/ → the stub issuer's /oauth2/auth redirects back
 * to /auth/callback/ with a code, the stub token endpoint answers, and the
 * auth runtime stores its session exactly as in production. The candidate
 * API (/matching/*) answers from the state below, which tests can inspect
 * (what was posted) and change (e.g. make checkout fail).
 */
export interface CandidateState {
  subscription: 'none' | 'active' | 'past_due' | 'cancelled';
  plan: string | null;
  /** Ranked matches returned by GET /matching/me/opportunities?filter=matches. */
  matches: unknown[];
  saved: unknown[];
  cvPresent: boolean;
  draft: { step: 1 | 2 | 3; fields: Record<string, unknown>; messages: unknown[] };
  /** POST bodies by path, for assertions. */
  posts: Record<string, unknown[]>;
  /** Next checkout response: a redirect URL, or an HTTP error. */
  checkout: { redirect_url?: string; status?: number; error?: string };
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
  /** Make the next PUT /me/cv fail with this status and problem body. */
  cvUploadError?: { status: number; body: Record<string, unknown> };
  /**
   * Match feedback votes by listing id. Undefined: the endpoint is not
   * deployed (404, as before the backend ships), so the UI must hide it.
   */
  feedback?: Record<string, { vote: string; reason?: string; reason_text?: string }>;
  /** Location nudge in force (with `feedback`): ISO-2 countries. */
  nudge?: string[];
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

function tokens() {
  const exp = Math.floor(NOW / 1000) + 3600 * 24 * 365 * 5;
  return {
    access_token: jwt({ sub: 'cand-1', exp }),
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
    });
  }
  if (path === '/me/opportunities') {
    const filter = url.searchParams.get('filter');
    const limit = Number(url.searchParams.get('limit') || 20);
    const rows = filter === 'starred' ? s.saved : filter === 'matches' ? s.matches : [...s.matches];
    if (!paid(s)) {
      // As the matching API does for unpaid candidates (PR 242): only the
      // unlocked matches, no score or apply URL, and a capped locked_count.
      const unlocked = new Set(s.matches.slice(0, FREE.visibleMatches).map((m) => (m as { opportunity_id: string }).opportunity_id));
      const keep = rows
        .filter((r) => filter === 'starred' || unlocked.has((r as { opportunity_id: string }).opportunity_id))
        .map((r) => ({ ...(r as object), score: undefined, apply_url: undefined }));
      const lockedCount = Math.min(Math.max(0, s.matches.length - FREE.visibleMatches), FREE.lockedPreview);
      return json(200, { items: keep, locked_count: filter === 'starred' ? undefined : lockedCount });
    }
    return json(200, { items: rows.slice(0, limit), next_cursor: rows.length > limit ? 'c2' : undefined });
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
    return json(200, { ok: true, cv_length: 1200, fully_processed: true });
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
    s.remindersOff = true;
    const until = iso(NOW + (s.passDaysLeft ?? 30) * DAY);
    return json(200, s.legacyPassShape ? { success: true, effective_date: until } : { success: true, effective_date: until, access_until: until });
  }
  if (path === '/billing/checkout' && method === 'POST') {
    // PR 259: a pass holder can only buy the next month in its last 7 days.
    if (paid(s) && (s.passDaysLeft ?? 30) > 7) {
      return json(409, { code: 'already_subscribed', detail: 'your pass is active; buy the next month in the last week of this one' });
    }
    if (s.checkout.status && s.checkout.status >= 400) {
      return json(s.checkout.status, { error: s.checkout.error ?? 'checkout unavailable' });
    }
    return json(200, { prompt_id: 'pr-1', status: 'pending', redirect_url: s.checkout.redirect_url });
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
  if (path === '/me/profile-fields') return json(200, s.profileFields ?? {});
  if (path === '/me/notifications') return json(200, {});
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
      if (url.pathname === '/oauth2/token') {
        return route.fulfill({ status: 200, headers: cors(), json: tokens() });
      }
      return route.fulfill({ status: 200, headers: cors(), json: {} });
    }
  );
}

function paid(s: CandidateState): boolean {
  return s.subscription === 'active' || s.subscription === 'past_due';
}
