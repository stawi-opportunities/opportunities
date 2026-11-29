import { createAuthRuntime, type AuthRuntime } from '@stawi/auth-runtime';
import { getConfig } from '@/utils/config';

// Module-level singleton. @stawi/auth-runtime 1.0+ doesn't manage a
// global instance itself (unlike 0.2.x), so callers share state by
// sharing an import. One instance across all React islands + any
// non-React module (e.g. API clients) that needs auth'd fetches.

let instance: AuthRuntime | null = null;

export const opportunitiesAuthScopes = ['openid', 'profile', 'offline_access'] as const;

/**
 * Where Hydra sends the browser after sign-out: the site root, the one
 * post-logout URI registered on the client (deployment repo,
 * opportunities-client-uris). The library default is the current page,
 * which Hydra rejects anywhere but "/".
 */
export function logoutRedirectURI(): string {
  return typeof window !== 'undefined' ? `${window.location.origin}/` : '/';
}

export function authRuntime(): AuthRuntime {
  if (instance) return instance;
  const cfg = getConfig();
  instance = createAuthRuntime({
    clientId: cfg.oidcClientID,
    installationId: cfg.oidcInstallationID,
    idpBaseUrl: cfg.oidcIssuer,
    apiBaseUrl: cfg.candidatesAPIURL,
    redirectUri: cfg.oidcRedirectURI,
    logoutRedirectUri: logoutRedirectURI(),
    scopes: [...opportunitiesAuthScopes],
    skipFedCM: true,
  });
  return instance;
}

// Test seam — resetting the singleton lets unit tests create a fresh
// runtime without the old one's state bleeding through.
export function __resetAuthRuntimeForTests(): void {
  instance?.destroy();
  instance = null;
}
