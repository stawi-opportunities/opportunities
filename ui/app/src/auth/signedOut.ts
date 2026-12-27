// Remembers that the operator signed out on purpose.
//
// After a logout the IdP session may still exist (the end-session request can
// fail, or the browser keeps the cookie), and /login would then silently sign
// the same account back in. The marker makes /login ask first instead. It is
// per-tab (sessionStorage) and cleared as soon as sign-in starts or succeeds.

const KEY = 'stawi.signedOut';

export function markSignedOut(): void {
  try {
    sessionStorage.setItem(KEY, '1');
  } catch {
    // Storage blocked: /login starts the flow as before.
  }
}

export function clearSignedOut(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    // Nothing to clear.
  }
}

export function wasSignedOut(): boolean {
  try {
    return sessionStorage.getItem(KEY) === '1';
  } catch {
    return false;
  }
}

/** Whether /login may start the OIDC flow on its own. */
export function shouldAutoStartLogin(opts: {
  ready: boolean;
  hasSession: boolean;
  askFirst: boolean;
  started: boolean;
}): boolean {
  return opts.ready && !opts.started && !opts.hasSession && !opts.askFirst;
}
