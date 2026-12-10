// The auth runtime remembers the return path without its #fragment, so a
// dashboard section (/dashboard/#saved) was lost across sign-in. We keep the
// fragment for that path in sessionStorage and put it back after the callback.
const KEY = 'stawi.login.returnHash';

/** A dashboard section (#saved) or an admin panel section (#stawi-admin/payments). */
const SECTION_HASH = /^#[\w-]+(?:\/[\w-]+)?$/;

/** Remember `#hash` for the path of `returnTo` (no-op without a hash). */
export function rememberReturnHash(returnTo: string): void {
  try {
    const i = returnTo.indexOf('#');
    if (i < 0) {
      sessionStorage.removeItem(KEY);
      return;
    }
    sessionStorage.setItem(
      KEY,
      JSON.stringify({ path: returnTo.slice(0, i), hash: returnTo.slice(i) })
    );
  } catch {
    /* storage blocked: the section is simply not restored */
  }
}

/** `target` with the remembered hash when it is the same page and has none. Used once. */
export function withReturnHash(target: string): string {
  try {
    const raw = sessionStorage.getItem(KEY);
    sessionStorage.removeItem(KEY);
    if (!raw || target.includes('#')) return target;
    const { path, hash } = JSON.parse(raw) as { path?: string; hash?: string };
    if (path === target && typeof hash === 'string' && SECTION_HASH.test(hash))
      return target + hash;
  } catch {
    /* ignore */
  }
  return target;
}

/**
 * `returnTo` with its remembered hash (not consumed), so the post-login
 * decision sees the section the user asked for (e.g. /dashboard/#settings,
 * which the onboarding gate leaves open).
 */
export function returnToWithHash(returnTo: string): string {
  try {
    const raw = sessionStorage.getItem(KEY);
    if (!raw || returnTo.includes('#')) return returnTo;
    const { path, hash } = JSON.parse(raw) as { path?: string; hash?: string };
    if (path === returnTo && typeof hash === 'string' && SECTION_HASH.test(hash)) {
      return returnTo + hash;
    }
  } catch {
    /* ignore */
  }
  return returnTo;
}
