/**
 * A job sent by WhatsApp or SMS comes back to the poster as a one-time link,
 * /post-job/?draft=<token>. The token is a credential: it is taken out of
 * the address bar at once (head.html does this before any other script;
 * takeDraftToken repeats it for safety), kept in sessionStorage so it
 * survives the sign-in redirect, and removed once the draft was claimed or
 * refused.
 */

export const DRAFT_KEY = 'stawi.postDraft';
const TOKEN = /^[A-Za-z0-9_-]{8,256}$/;

type Loc = Pick<Location, 'href'>;
type Hist = Pick<History, 'replaceState' | 'state'>;

/**
 * Move a ?draft= token from the URL into sessionStorage (dropping it from
 * the address bar either way) and return the pending token, if any.
 */
export function takeDraftToken(
  loc: Loc = window.location,
  hist: Hist = window.history,
  storage: Storage = sessionStorage
): string | null {
  try {
    const u = new URL(loc.href);
    const t = u.searchParams.get('draft');
    if (t !== null) {
      if (TOKEN.test(t)) storage.setItem(DRAFT_KEY, t);
      u.searchParams.delete('draft');
      hist.replaceState(hist.state, '', u.pathname + u.search + u.hash);
    }
    const kept = storage.getItem(DRAFT_KEY);
    return kept && TOKEN.test(kept) ? kept : null;
  } catch {
    return null;
  }
}

/** Forget the token (claimed, refused, or no longer usable). */
export function clearDraftToken(storage: Storage = sessionStorage) {
  try {
    storage.removeItem(DRAFT_KEY);
  } catch {
    /* ignore */
  }
}
