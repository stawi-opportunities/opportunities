/**
 * Post-login destination resolution.
 *
 * Content return paths win. Otherwise destination is the canonical
 * resolveUserStage homePath so auth callback cannot disagree with
 * HomeRedirect / Onboarding leave / subscription gate for the same status:
 *
 *   entitled (active), paused        → /dashboard/
 *   unpaid (none | cancelled|…)      → /onboarding/
 *   unknown (trial, weird, …)        → /dashboard/  (subscription_error shell)
 *
 * Profile readiness is not loaded at callback (profileReady=null), so
 * unpaid defaults to intake and entitled defaults to dashboard_setup —
 * both stable homes that match later full context resolution.
 */

import { resolveUserStage } from '@/utils/userStage';
import { isOnboardingExemptDashboardRoute, onboardingPathFor } from '@/utils/onboardingGate';
import { hasAdminPanelRole, isAdminPanelHash } from '@/auth/tokenRoles';

/**
 * Sanitize a stashed return path. Only same-origin relative paths are
 * allowed: rejects absolute URLs and anything that is, or normalises to, a
 * protocol-relative URL. The check runs on the NORMALISED path, because dot
 * segments and backslashes collapse: `/.//evil.com`, `/%2e//evil.com`,
 * `/a/..//evil.com` and `/./\evil.com` all become `//evil.com`, which a
 * browser treats as another host.
 */
export function sanitizeReturnTo(raw: string | null | undefined): string {
  if (!raw || typeof raw !== 'string') return '/';
  const trimmed = raw.trim();
  if (!trimmed.startsWith('/') || trimmed.startsWith('//') || trimmed.startsWith('/\\')) return '/';
  try {
    const u = new URL(trimmed, 'http://local.invalid');
    if (u.origin !== 'http://local.invalid') return '/';
    const path = u.pathname || '/';
    if (path.startsWith('//') || path.startsWith('/\\')) return '/';
    return path + (u.search || '') + (u.hash || '');
  } catch {
    return '/';
  }
}

/** Public listing detail paths users may return to after login-to-apply. */
const CONTENT_DETAIL = /^\/(jobs|scholarships|tenders|deals|funding)\/[^/]+\/?/;

/**
 * True when returnTo is an opportunity detail page (or has apply intent).
 * Browse is free; apply requires auth — we must restore the listing after login.
 */
export function isContentReturnPath(path: string): boolean {
  const dest = sanitizeReturnTo(path);
  if (CONTENT_DETAIL.test(dest.split('?')[0] ?? '')) return true;
  try {
    const u = new URL(dest, 'http://local.invalid');
    if (u.searchParams.get('apply') === '1') return true;
  } catch {
    /* ignore */
  }
  return false;
}

/**
 * True when returnTo carries the pricing subscribe intent
 * (`/pricing/?plan=…&checkout=1`). The pricing island starts checkout as
 * soon as the session is back, so this must survive the stage resolution.
 */
export function isCheckoutReturnPath(path: string): boolean {
  const dest = sanitizeReturnTo(path);
  try {
    const u = new URL(dest, 'http://local.invalid');
    if (u.origin !== 'http://local.invalid') return false;
    return (
      (u.pathname === '/pricing/' || u.pathname === '/pricing') &&
      u.searchParams.get('checkout') === '1' &&
      !!u.searchParams.get('plan')
    );
  } catch {
    return false;
  }
}

export type SubscriptionStatus = 'active' | 'none' | 'canceled' | 'paused' | string;

/**
 * Decide where to send the browser after a successful OIDC code exchange.
 *
 * Content return paths (job detail after Apply → sign-in) win for everyone.
 * Otherwise uses resolveUserStage.homePath (same island as every other surface).
 */
export function resolvePostLoginPath(
  returnTo: string | null | undefined,
  subscriptionStatus: SubscriptionStatus,
  freeTierDashboard?: boolean,
  onboardingDone?: boolean | null,
  /** The session's token roles, when known (the admin panel's onboarding exemption). */
  roles?: readonly string[]
): string {
  const dest = sanitizeReturnTo(returnTo);

  // An admin settings panel link (#stawi-admin…) comes back as it was, for
  // the panel's roles: before onboarding, and to the page it was opened on
  // (a fresh sign-in for a sensitive save returns there).
  const destHash = dest.includes('#') ? dest.slice(dest.indexOf('#')) : '';
  if (roles && hasAdminPanelRole(roles) && isAdminPanelHash(destHash)) {
    return dest;
  }

  // The admin SPA shares this callback; its own gate checks the admin role.
  if (/^\/admin(\/|$)/.test(dest)) {
    return dest;
  }

  // Posting a job is not job seeking: a household that signed in to post
  // goes back to the form, never through seeker onboarding.
  if (/^\/post-job(\/|$|[?#])/.test(dest)) {
    return dest;
  }

  // Subscribe intent wins over the onboarding minimum: the pricing island
  // opens checkout at once and falls back to onboarding only when checkout
  // needs a profile or contact first.
  if (isCheckoutReturnPath(dest)) {
    return dest;
  }

  // Onboarding minimum first (server verdict). Settings / subscription
  // stay reachable; a job the seeker signed in to apply for is where
  // onboarding sends them afterwards.
  if (onboardingDone === false) {
    const [pathAndQuery = '', hash = ''] = dest.split('#');
    const [path = '', query = ''] = pathAndQuery.split('?');
    if (path.startsWith('/dashboard') && isOnboardingExemptDashboardRoute(hash, query, roles)) {
      return dest;
    }
    return onboardingPathFor(isContentReturnPath(dest) ? dest : null);
  }

  // Login-to-apply / mid-browse: always restore the listing.
  if (isContentReturnPath(dest)) {
    return dest;
  }

  const stage = resolveUserStage({
    authReady: true,
    hasSession: true,
    subscriptionLoading: false,
    subscriptionError: false,
    subscriptionStatus,
    billingReturn: false,
    // Profile not loaded at callback — unpaid → intake; entitled → setup home.
    profileLoading: false,
    profileReady: null,
    freeTierDashboard,
  });

  // Preserve deep links only when already on the stage island.
  if (stage.onboardingAllowed) {
    if (dest.startsWith('/onboarding')) return dest;
    // Free tier: an unpaid user who signed in from the dashboard stays there.
    if (stage.dashboardAllowed && dest.startsWith('/dashboard')) return dest;
    return stage.homePath;
  }

  if (dest.startsWith('/dashboard')) return dest;
  return stage.homePath;
}
