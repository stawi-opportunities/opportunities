// PostHog client-side wrapper.
//
// PostHog autocaptures pageviews, clicks, form submissions, and web
// vitals out of the box; the custom events here (`job_view`,
// `job_view_engaged`, `apply_click`) layer on top of that for the
// funnel queries we care about. Session replay is enabled by default
// — PostHog samples internally so we don't pay per-session.
//
// `initPostHog` is idempotent so AppProviders mounting once per React
// island doesn't double-init. Every helper is a no-op when the API
// key is missing — branch previews / local dev stay silent without
// per-callsite branching, matching the OpenObserve / GA4 shape this
// module replaced.

import type { PostHog } from 'posthog-js';

import { optional } from '@/pageFiles';
import { getConfig } from '@/utils/config';
import { setGA4User, trackGA4 } from './ga4';

// posthog-js is ~60 KB gzipped, so it is loaded after the page is idle
// instead of on the critical path. Calls made before it arrives are queued
// and replayed in order; nothing is lost.
let initialised = false;
let client: PostHog | null = null;
const queue: Array<(p: PostHog) => void> = [];

function withClient(fn: (p: PostHog) => void): void {
  if (!initialised) return;
  if (client) fn(client);
  else queue.push(fn);
}

function whenIdle(cb: () => void): void {
  const w = window as Window & {
    requestIdleCallback?: (cb: () => void, o?: { timeout: number }) => number;
  };
  const run = () =>
    w.requestIdleCallback ? w.requestIdleCallback(cb, { timeout: 4000 }) : setTimeout(cb, 1500);
  if (document.readyState === 'complete') run();
  else window.addEventListener('load', run, { once: true });
}

/**
 * PostHog options. Privacy: every input's value is masked in session
 * replay (maskAllInputs: a note to an employer, a job post's text), and an
 * element with the class ph-no-capture (PostHog's default block class) is
 * neither autocaptured nor recorded.
 */
export function posthogOptions(posthogHost: string) {
  return {
    api_host: posthogHost || 'https://us.i.posthog.com',
    // Autocapture covers pageviews + clicks + form submits across every
    // React island without per-component instrumentation. The custom
    // `capture` events below are layered on top for funnel queries.
    capture_pageview: true,
    autocapture: true,
    // Web vitals (LCP, CLS, INP) — these used to live in OpenObserve
    // RUM. PostHog ships them as performance events in 1.137+.
    capture_performance: true,
    // Session replay is sampled server-side per the project's recording
    // settings; the flag here just enables eligibility. Every input is
    // masked; structural DOM + navigations are captured.
    session_recording: {
      maskAllInputs: true,
      blockClass: 'ph-no-capture',
    },
  };
}

/**
 * Initialise PostHog. Returns true when init ran (or already had run),
 * false when the API key is missing.
 */
export function initPostHog(): boolean {
  if (initialised) return true;
  if (typeof window === 'undefined') return false;
  const { posthogApiKey, posthogHost } = getConfig();
  if (!posthogApiKey) {
    if (typeof console !== 'undefined') {
      console.debug('[posthog] disabled: missing posthogApiKey');
    }
    return false;
  }
  initialised = true;
  whenIdle(() => {
    optional(import('posthog-js')).then(
      ({ default: posthog }) => {
        posthog.init(posthogApiKey, posthogOptions(posthogHost));
        client = posthog;
        for (const fn of queue.splice(0)) fn(posthog);
      },
      (err: unknown) => console.debug('[posthog] not loaded:', err)
    );
  });
  return true;
}

/**
 * Attach an authenticated profile to the active session. Passing null
 * resets the identity (use on sign-out). Mirrors the previous
 * setAnalyticsUser signature so AuthProvider didn't need a code
 * change beyond the import path.
 */
export function setAnalyticsUser(
  user: {
    id: string;
    name?: string;
    email?: string;
    plan?: string;
  } | null
): void {
  setGA4User(user?.id ?? null);
  if (!user || !user.id) {
    // reset() detaches the distinct_id from the device and starts a
    // fresh anonymous session — the right behaviour when the user
    // signs out.
    withClient((p) => p.reset());
    return;
  }
  withClient((p) =>
    p.identify(user.id, {
      // PostHog stores these as `person properties` keyed off
      // distinct_id, so re-identifying with the same id updates the
      // existing person.
      email: user.email,
      name: user.name,
      plan: user.plan,
    })
  );
}

/**
 * Add or update a single session-wide attribute. Stored on the
 * current person via PostHog's person properties.
 */
export function setAnalyticsContext(key: string, value: unknown): void {
  withClient((p) => p.setPersonProperties({ [key]: value }));
}

/** Send one event to every configured tool (PostHog and GA4). */
function capture(name: string, props: Record<string, unknown> = {}): void {
  withClient((p) => p.capture(name, props));
  trackGA4(name, props);
}

// ---- Event helpers --------------------------------------------------
//
// Custom events go through `posthog.capture(name, properties)`. The
// event name + property keys define the schema queried in the
// PostHog UI, so keep them stable.

export interface JobViewAttrs {
  canonical_job_id?: string;
  slug: string;
  category?: string;
  company?: string;
  country?: string;
  ui_language: string;
  referrer: string;
}

export function trackJobView(attrs: JobViewAttrs): void {
  capture('job_view', { ...attrs });
}

export interface JobViewEngagedAttrs {
  canonical_job_id?: string;
  slug: string;
  dwell_ms: number;
  scroll_depth_pct: number;
}

export function trackJobViewEngaged(attrs: JobViewEngagedAttrs): void {
  capture('job_view_engaged', { ...attrs });
}

export interface ApplyClickAttrs {
  canonical_job_id?: string;
  slug: string;
  company?: string;
  apply_url: string;
  dwell_ms: number;
}

export function trackApplyClick(attrs: ApplyClickAttrs): void {
  capture('apply_click', { ...attrs });
}

/** Where a WhatsApp group link was shown. */
export type WhatsAppPlacement = 'dashboard_card' | 'onboarding' | 'settings_help' | 'post_payment';

export function trackWhatsAppJoin(placement: WhatsAppPlacement): void {
  capture('whatsapp_join_click', { placement });
}

/** Where an outbound link to another job board was shown. */
export type ExternalBoardPlacement = 'search_results' | 'search_empty' | 'matches';

export interface ExternalBoardClickAttrs {
  board: string;
  placement: ExternalBoardPlacement;
  country?: string;
  has_query: boolean;
}

/** A seeker followed a link-out to another job board (the URL itself is not sent). */
export function trackExternalBoardClick(attrs: ExternalBoardClickAttrs): void {
  capture('external_board_click', { ...attrs });
}

/** How an application attempt ended. Never the note or contact data. */
export function trackApplyResult(outcome: string, jobId?: string): void {
  capture('apply_result', { outcome, ...(jobId ? { job_id: jobId } : {}) });
}

/** A sign-in attempt that failed (reason only, no credentials). */
export function trackLoginFailed(reason: string): void {
  capture('login_failed', { reason });
}
