import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render } from '@testing-library/react';

// The runtime is the boundary to @stawi/auth-runtime (an external package);
// the test checks what the provider asks of it on sign-out.
const logout = vi.fn(() => Promise.resolve());
const ensureAuthenticated = vi.fn(() => Promise.resolve());
const forceLogin = vi.fn(() => Promise.resolve());
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => 'authenticated',
    onAuthStateChange: () => () => undefined,
    getClaims: () => Promise.resolve({}),
    prefetchDiscovery: () => Promise.resolve(),
    ensureAuthenticated,
    forceLogin,
    logout,
  }),
}));
vi.mock('@/analytics/posthog', () => ({ setAnalyticsUser: vi.fn() }));

import { PENDING_KEY } from '@/postjob/pending';
import { AuthProvider, useAuth } from '../AuthProvider';

function AuthActions({
  onReady,
}: {
  onReady: (actions: { login: () => Promise<void>; logout: () => Promise<void> }) => void;
}) {
  const { login, logout } = useAuth();
  onReady({ login, logout });
  return null;
}

describe('AuthProvider sign-out', () => {
  beforeEach(() => {
    sessionStorage.clear();
    logout.mockClear();
    ensureAuthenticated.mockClear();
    forceLogin.mockClear();
  });

  // A background end-session request from stawicv.com to oauth2.stawi.org is
  // cross-site: where third-party cookies are blocked it carries no Hydra
  // cookie and the session survives. Sign-out must navigate the page there.
  it('ends the Hydra session by top-level redirect', async () => {
    let actions: { login: () => Promise<void>; logout: () => Promise<void> } | undefined;
    render(
      <AuthProvider>
        <AuthActions onReady={(a) => (actions = a)} />
      </AuthProvider>
    );
    // What the poster typed is not left for whoever signs in next.
    sessionStorage.setItem(PENDING_KEY, '{}');
    await act(async () => {
      await actions!.logout();
    });
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull();
    expect(logout).toHaveBeenCalledTimes(1);
    expect(logout).toHaveBeenCalledWith({ redirectToIdP: true });
  });

  it('forces prompt=login on the next sign-in so a different account can be chosen', async () => {
    let actions: { login: () => Promise<void>; logout: () => Promise<void> } | undefined;
    render(
      <AuthProvider>
        <AuthActions onReady={(a) => (actions = a)} />
      </AuthProvider>
    );
    await act(async () => {
      await actions!.logout();
    });
    await act(async () => {
      await actions!.login();
    });
    expect(forceLogin).toHaveBeenCalledTimes(1);
    expect(ensureAuthenticated).not.toHaveBeenCalled();
  });
});
