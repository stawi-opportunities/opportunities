/** sessionStorage: the admin panel links already sent to sign-in. */
export const SIGN_IN_ASKED_KEY = 'stawi.admin.signInAsked';

/** Links (path + hash) already sent to sign-in. */
export function readSignInAsked(): string[] {
  try {
    const v: unknown = JSON.parse(sessionStorage.getItem(SIGN_IN_ASKED_KEY) ?? '[]');
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : [];
  } catch {
    return [];
  }
}

/** Records `links`, or forgets them all with null (after a sign-in). */
export function writeSignInAsked(links: string[] | null): void {
  try {
    if (links === null) sessionStorage.removeItem(SIGN_IN_ASKED_KEY);
    else sessionStorage.setItem(SIGN_IN_ASKED_KEY, JSON.stringify(links));
  } catch {
    /* storage blocked: at worst sign-in is offered again on a reload */
  }
}
