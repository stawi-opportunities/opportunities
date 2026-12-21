import { useEffect, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import { startLoginReturningTo } from '@/auth/startLogin';
import { sanitizeReturnTo } from '@/auth/postLoginRedirect';
import { clearSignedOut, shouldAutoStartLogin, wasSignedOut } from '@/auth/signedOut';

/** Where to go after sign-in: ?next= when it is a same-site path, else the dashboard. */
export function loginDestination(search: string, hash = ''): string {
  const next = new URLSearchParams(search).get('next');
  const dest = sanitizeReturnTo(next);
  const base = !next || dest === '/' || dest.startsWith('/login') ? '/dashboard/' : dest;
  // An unencoded /login/?next=/dashboard/#saved puts "#saved" on the login
  // URL, not in next: carry it over unless next already has its own.
  const frag = /^#[\w-]+$/.test(hash) ? hash : '';
  return frag && !base.includes('#') ? base + frag : base;
}

/**
 * /login/: signed in → straight to the destination; signed out → the OIDC
 * flow starts at once. If it cannot start, say so and offer a retry.
 */
export default function LoginRedirect() {
  const { ready, hasSession, login } = useAuth();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const started = useRef(false);
  // An intentional logout must not silently sign the same account back in.
  const [askFirst, setAskFirst] = useState(() => wasSignedOut());
  const dest = loginDestination(
    typeof window === 'undefined' ? '' : window.location.search,
    typeof window === 'undefined' ? '' : window.location.hash
  );

  async function go() {
    setBusy(true);
    setError('');
    const res = await startLoginReturningTo(login, dest);
    if (!res.ok) {
      setError(res.message || 'Sign-in was cancelled.');
      setBusy(false);
    }
  }

  useEffect(() => {
    if (!ready || started.current) return;
    if (hasSession) {
      clearSignedOut();
      window.location.replace(dest);
      return;
    }
    if (!shouldAutoStartLogin({ ready, hasSession, askFirst, started: started.current })) return;
    started.current = true;
    void go();
  }, [ready, hasSession, askFirst]);

  return (
    <div className="flex min-h-[50vh] items-center justify-center px-4 py-16">
      <div className="panel w-full max-w-md text-center">
        <h1 className="text-lg font-semibold text-main">
          {error
            ? 'Sign-in did not start'
            : askFirst
              ? 'You have been signed out'
              : 'Taking you to sign in'}
        </h1>
        {error ? (
          <>
            <p className="mt-2 text-sm text-secondary" role="alert">
              {error}
            </p>
            <div className="mt-6 flex items-center justify-center gap-3">
              <button
                type="button"
                className="btn-primary"
                onClick={() => void go()}
                disabled={busy}
              >
                Try again
              </button>
              <a href="/jobs/" className="btn-secondary">
                Browse jobs
              </a>
            </div>
          </>
        ) : askFirst ? (
          <>
            <p className="mt-2 text-sm text-secondary">
              Sign in again to continue - use the account you want, or another one.
            </p>
            <div className="mt-6 flex items-center justify-center gap-3">
              <button
                type="button"
                className="btn-primary"
                onClick={() => {
                  clearSignedOut();
                  setAskFirst(false);
                }}
              >
                Sign in
              </button>
              <a href="/jobs/" className="btn-secondary">
                Browse jobs
              </a>
            </div>
          </>
        ) : (
          <p className="mt-2 text-sm text-secondary" aria-live="polite">
            You will come straight back here once you are signed in.
          </p>
        )}
      </div>
    </div>
  );
}
