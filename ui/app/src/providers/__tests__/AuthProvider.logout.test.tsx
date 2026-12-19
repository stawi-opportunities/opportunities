import { describe, expect, it, vi } from 'vitest';
import { act, render } from '@testing-library/react';

// The runtime is the boundary to @stawi/auth-runtime (an external package);
// the test checks what the provider asks of it on sign-out.
const logout = vi.fn(() => Promise.resolve());
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => 'authenticated',
    onAuthStateChange: () => () => undefined,
    getClaims: () => Promise.resolve({}),
    prefetchDiscovery: () => Promise.resolve(),
    logout,
  }),
}));
vi.mock('@/analytics/posthog', () => ({ setAnalyticsUser: vi.fn() }));

import { PENDING_KEY } from '@/postjob/pending';
import { AuthProvider, useAuth } from '../AuthProvider';

function SignOut({ onReady }: { onReady: (fn: () => Promise<void>) => void }) {
  onReady(useAuth().logout);
  return null;
}

describe('AuthProvider sign-out', () => {
  // A background end-session request from stawicv.com to oauth2.stawi.org is
  // cross-site: where third-party cookies are blocked it carries no Hydra
  // cookie and the session survives. Sign-out must navigate the page there.
  it('ends the Hydra session by top-level redirect', async () => {
    let signOut: (() => Promise<void>) | undefined;
    render(
      <AuthProvider>
        <SignOut onReady={(fn) => (signOut = fn)} />
      </AuthProvider>
    );
    // What the poster typed is not left for whoever signs in next.
    sessionStorage.setItem(PENDING_KEY, '{}');
    await act(async () => {
      await signOut!();
    });
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull();
    expect(logout).toHaveBeenCalledTimes(1);
    expect(logout).toHaveBeenCalledWith({ redirectToIdP: true });
  });
});
