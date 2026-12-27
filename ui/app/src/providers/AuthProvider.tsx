import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { clearSignedOut, markSignedOut } from '@/auth/signedOut';
import { ensureSignedIn } from '@/auth/signIn';
import type { AuthRuntime, AuthState } from '@stawi/auth-runtime';
import { authRuntime } from '@/auth/runtime';
import { isSessionPresent } from '@/auth/session';
import { clearPendingPosts } from '@/postjob/pending';
import { setAnalyticsUser, trackLoginFailed } from '@/analytics/posthog';

// Thin context around the module-level runtime singleton. Every React
// island that's wrapped in <AuthProvider> gets the same instance, and
// non-React modules (api clients) can read it via authRuntime().

interface AuthCtx {
  /** Raw runtime state machine value. */
  state: AuthState;
  /**
   * Sticky session flag: true once we've seen authenticated (or are mid-refresh).
   * Only clears on a definitive unauthenticated transition. Prefer this for
   * "show avatar vs Sign in" decisions so token refresh never flickers UI.
   */
  hasSession: boolean;
  /** True until the runtime leaves initializing (first paint of definitive UI). */
  ready: boolean;
  runtime: AuthRuntime;
  login: () => Promise<void>;
  logout: () => Promise<void>;
}

const Ctx = createContext<AuthCtx | null>(null);

function writeAuthedHint(hasSession: boolean) {
  try {
    if (hasSession) localStorage.setItem('stawi.authed', '1');
    else localStorage.removeItem('stawi.authed');
  } catch {
    // private mode / storage blocked
  }
  // Hugo chrome shows signed-in links / hides sign-up prompts off this
  // attribute (see assets/css/main.css, data-auth).
  document.documentElement.toggleAttribute('data-authed', hasSession);
}

/** Sticky session from the sync localStorage hint, so returning users don't
 *  flash "Sign in" before IndexedDB session restore finishes. */
function seedHasSession(runtime: AuthRuntime): boolean {
  if (isSessionPresent(runtime.getState())) return true;
  try {
    return localStorage.getItem('stawi.authed') === '1';
  } catch {
    return false;
  }
}

export function AuthProvider({
  children,
  hydrating = false,
}: {
  children: ReactNode;
  /**
   * The island is hydrating server markup (ssr/mount.tsx): the first render
   * must be ServerAuthProvider's (signed out, not ready) or React discards
   * the server HTML. The real state is applied right after, on mount.
   */
  hydrating?: boolean;
}) {
  const runtime = useMemo(() => authRuntime(), []);
  const [state, setState] = useState<AuthState>(() =>
    hydrating ? 'initializing' : runtime.getState()
  );
  const [hasSession, setHasSession] = useState<boolean>(() =>
    hydrating ? false : seedHasSession(runtime)
  );
  const hasSessionRef = useRef(hasSession);
  hasSessionRef.current = hasSession;

  const applyState = useCallback(
    (next: AuthState) => {
      setState(next);

      if (isSessionPresent(next)) {
        setHasSession(true);
        writeAuthedHint(true);
        if (next === 'authenticated') clearSignedOut();
      } else if (next === 'unauthenticated') {
        setHasSession(false);
        writeAuthedHint(false);
        clearPendingPosts();
      }
      // initializing / error: keep sticky hasSession (no flicker)

      if (next === 'authenticated') {
        runtime.getClaims().then(
          (claims) => {
            const id = String(claims.sub ?? '');
            if (id) {
              setAnalyticsUser({
                id,
                name: String(claims.name ?? claims.preferred_username ?? ''),
                email: String(claims.email ?? ''),
              });
            }
          },
          () => setAnalyticsUser(null)
        );
      } else if (next === 'unauthenticated') {
        setAnalyticsUser(null);
      }
    },
    [runtime]
  );

  useEffect(() => {
    if (hydrating && seedHasSession(runtime)) setHasSession(true);
    // Sync immediately — onAuthStateChange only fires *future* transitions,
    // so if the worker already restored tokens before this island mounted we
    // would otherwise stay stuck on the useState() snapshot.
    applyState(runtime.getState());

    const unsub = runtime.onAuthStateChange((next) => {
      applyState(next);
    });

    // Warm OIDC discovery. Does not change auth state by itself.
    if (runtime.getState() === 'initializing') {
      runtime.prefetchDiscovery().catch(() => {
        /* discovery failure surfaces via normal auth path */
      });
    }

    return unsub;
  }, [runtime, applyState, hydrating]);

  const ready = state !== 'initializing';

  const value = useMemo<AuthCtx>(
    () => ({
      state,
      hasSession,
      ready,
      runtime,
      login: async () => {
        try {
          await ensureSignedIn(runtime);
        } catch (e) {
          trackLoginFailed(e instanceof Error ? e.message : String(e));
          throw e;
        }
      },
      // Sign-out ends Hydra's session by navigating the page to its
      // end-session endpoint. The site and oauth2 are different sites, so a
      // background request would go without Hydra's cookie wherever
      // third-party cookies are blocked, and the session would survive.
      logout: async () => {
        // /login asks before starting the flow after an intentional logout.
        markSignedOut();
        clearPendingPosts();
        await runtime.logout({ redirectToIdP: true });
      },
    }),
    [state, hasSession, ready, runtime]
  );

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth(): AuthCtx {
  const ctx = useContext(Ctx);
  if (!ctx) throw new Error('useAuth must be used inside <AuthProvider>');
  return ctx;
}

/**
 * Signed-out auth context for server rendering (ssr/render.tsx): no runtime,
 * no storage, never ready. Public islands render their anonymous view.
 */
export function ServerAuthProvider({ children }: { children: ReactNode }) {
  const value: AuthCtx = {
    state: 'initializing',
    hasSession: false,
    ready: false,
    runtime: null as unknown as AuthRuntime,
    login: async () => undefined,
    logout: async () => undefined,
  };
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}
