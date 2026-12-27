import type { AuthRuntime } from '@stawi/auth-runtime';
import { wasSignedOut } from './signedOut';

/**
 * Starts sign-in for the site. After an intentional logout the IdP may still
 * hold a browser session, so ask it to prompt for login instead of silently
 * returning the same account. The marker stays until a session exists, so a
 * cancelled or failed attempt still forces the next one.
 */
export async function ensureSignedIn(runtime: AuthRuntime): Promise<void> {
  if (wasSignedOut()) {
    await runtime.forceLogin();
    return;
  }
  await runtime.ensureAuthenticated();
}
