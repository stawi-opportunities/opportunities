/**
 * Onboarding gate: a signed-in seeker who has not given the minimum we need
 * to match them (the job they want + a country) is sent to /onboarding/
 * before the rest of the app.
 *
 * The server decides (GET /me/subscription → onboarding.complete); the UI
 * only derives from it:
 *   - complete === true   → no gate
 *   - complete === false  → gate (onboarding first)
 *   - field missing       → "unknown": an older backend, never gate
 *
 * Loop breaker: right after a successful onboarding submit the browser
 * remembers it for a few minutes, so a replica or cache that still answers
 * "incomplete" cannot bounce the seeker straight back.
 */
import type { MeSubscription } from '@/api/profile';

/** Answer for the gate: true/false from the server, null when unknown. */
export function onboardingComplete(
  sub: Pick<MeSubscription, 'onboarding'> | null | undefined
): boolean | null {
  const o = sub?.onboarding;
  if (!o || typeof o.complete !== 'boolean') return null;
  if (!o.complete && onboardingRecentlyCompleted()) return null;
  return o.complete;
}

const JUST_DONE_KEY = 'stawi.onboarding.completed_at';
const JUST_DONE_TTL_MS = 10 * 60 * 1000;

/** Call after POST /candidates/onboard succeeds. */
export function markOnboardingCompleted(now = Date.now()): void {
  try {
    sessionStorage.setItem(JUST_DONE_KEY, String(now));
  } catch {
    /* storage blocked: the server answer alone decides */
  }
}

export function onboardingRecentlyCompleted(now = Date.now()): boolean {
  try {
    const at = Number(sessionStorage.getItem(JUST_DONE_KEY));
    return Number.isFinite(at) && at > 0 && now - at >= 0 && now - at < JUST_DONE_TTL_MS;
  } catch {
    return false;
  }
}

/**
 * Dashboard routes an incomplete seeker may still open: Settings (account,
 * notifications, sign out, delete account), the admin settings panel
 * (#stawi-admin) and the subscription tab, plus
 * checkout returns.
 */
/** Token roles that may open the admin settings panel. */
const ADMIN_PANEL_ROLES = ['owner', 'admin', 'internal'];

export function isOnboardingExemptDashboardRoute(
  hash: string,
  search: string,
  /** The session's token roles, when known; the admin panel is exempt only for its roles. */
  roles?: readonly string[]
): boolean {
  const h = hash.replace(/^#/, '').split('?')[0] ?? '';
  if (h === 'settings' || h === 'billing') return true;
  // The admin settings panel (#stawi-admin[/<section>]) opens over any page,
  // for those allowed to use it. Without roles to go on, it stays open.
  if (h === 'stawi-admin' || h.startsWith('stawi-admin/')) {
    return !roles || roles.some((r) => ADMIN_PANEL_ROLES.includes(r));
  }
  const params = new URLSearchParams(search);
  if (params.get('tab') === 'subscription' && (!h || h === 'settings')) return true;
  // Paying a pending checkout by card instead (hosted checkout hand-back).
  if (params.get('checkout_alternative') === 'card') return true;
  const billing = params.get('billing');
  return billing === 'success' || billing === 'pending' || billing === 'failed';
}

/**
 * Where onboarding sends the seeker when it is done: a same-site path they
 * were heading to (`?next=`, e.g. a job they signed in to apply for), else
 * their first matches.
 */
export const FIRST_MATCHES_PATH = '/dashboard/?welcome=1#matches';

/** /onboarding/ URL that returns to `dest` afterwards (only for real destinations). */
export function onboardingPathFor(dest: string | null | undefined): string {
  if (!dest || dest === '/' || dest.startsWith('/onboarding') || dest.startsWith('/dashboard')) {
    return '/onboarding/';
  }
  return `/onboarding/?next=${encodeURIComponent(dest)}`;
}
