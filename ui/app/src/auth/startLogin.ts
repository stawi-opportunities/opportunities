import { rememberReturnHash } from './returnHash';
/**
 * Kick off the same OIDC flow as the nav Sign-in control.
 * Does not navigate to /onboarding/ first — returnTo is the current page,
 * and /auth/callback/ routes paid → dashboard, unpaid → onboarding.
 */
export async function startLogin(
  login: () => Promise<void>
): Promise<{ ok: true } | { ok: false; message: string }> {
  try {
    await login();
    // Successful redirect never resolves (page unloads). If we return,
    // FedCM completed in-place without a full redirect.
    return { ok: true };
  } catch (err) {
    const msg =
      err instanceof Error && err.message
        ? err.message
        : 'Could not start sign-in. Check your connection and try again.';
    // User dismissals are not hard failures — stay on the page quietly.
    if (/dismiss|abort|cancel/i.test(msg)) {
      return { ok: false, message: '' };
    }
    return { ok: false, message: 'Could not start sign-in. Try again in a moment.' };
  }
}

/**
 * Start sign-in so the user returns to `returnTo` instead of the current page.
 *
 * The auth runtime stashes window.location as its return path, so the URL is
 * swapped just before the redirect and put back if sign-in does not leave the
 * page (error, dismissal or in-place completion). The visible URL therefore
 * never stays rewritten on a page the user is still looking at.
 */
export async function startLoginReturningTo(
  login: () => Promise<void>,
  returnTo: string
): Promise<{ ok: true } | { ok: false; message: string }> {
  const original = window.location.pathname + window.location.search + window.location.hash;
  rememberReturnHash(returnTo);
  let swap = returnTo !== original;
  if (swap) {
    try {
      window.history.replaceState(window.history.state, '', returnTo);
    } catch {
      // Not a same-origin path (SecurityError): sign in returning here instead.
      swap = false;
    }
  }
  const result = await startLogin(login);
  if (swap) window.history.replaceState(window.history.state, '', original);
  return result;
}
