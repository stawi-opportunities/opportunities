/**
 * The invite token is a credential. It is moved off the URL as soon as the
 * page reads it: kept in this tab's sessionStorage (so it survives the
 * sign-in round trip, whose returnTo is the token-free /ats/invite) and
 * removed from the address bar and history. Accepting, or leaving the
 * invite page, clears it.
 */
const KEY = "hire_invite_token";

/** Takes the token off the URL (if there) into the tab's storage; returns it. */
export function captureInviteToken(fromUrl: string): string {
  if (fromUrl) {
    try {
      sessionStorage.setItem(KEY, fromUrl);
    } catch {
      /* private mode: the token stays in memory only */
    }
  }
  if (typeof window !== "undefined" && window.location.search.includes("token=")) {
    window.history.replaceState(window.history.state, "", window.location.pathname);
  }
  return fromUrl || storedInviteToken();
}

export function storedInviteToken(): string {
  try {
    return sessionStorage.getItem(KEY) ?? "";
  } catch {
    return "";
  }
}

export function clearInviteToken(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    /* nothing stored */
  }
}
