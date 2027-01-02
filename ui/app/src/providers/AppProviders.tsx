import { useEffect, type ReactNode } from 'react';
import type { DehydratedState } from '@tanstack/react-query';
import { QueryProvider } from './QueryProvider';
import { AuthProvider } from './AuthProvider';
import { ToastProvider } from './ToastProvider';
import { ThemeProvider } from './ThemeProvider';
import { I18nProvider } from '@/i18n/I18nProvider';
import { initPostHog } from '@/analytics/posthog';
import { initGA4 } from '@/analytics/ga4';

// Fire the analytics init exactly once per page load ΓÇö not per React
// island. Every Hugo page mounts its own React root through
// AppProviders, and without this guard we'd double-init, which
// produces duplicate session signals.
let analyticsInitCalled = false;
function ensureAnalyticsInitOnce() {
  if (analyticsInitCalled) return;
  analyticsInitCalled = true;
  initPostHog();
  initGA4();
}

/**
 * Top-level provider tree rendered around every React island.
 * Order matters: auth is the root so react-query hooks can call
 * getAccessToken() without additional wiring. I18nProvider is innermost
 * so components everywhere can call useI18n() without extra wiring.
 */
export function AppProviders({
  children,
  initialState,
  hydrating = false,
}: {
  children: ReactNode;
  initialState?: DehydratedState;
  /** Hydrating server markup: providers start from the server's view. */
  hydrating?: boolean;
}) {
  // Run once on first mount. Inside an effect so SSR/static HTML
  // generation (Hugo + prerender paths) doesn't touch window.
  useEffect(() => {
    ensureAnalyticsInitOnce();
  }, []);

  return (
    <ThemeProvider>
      <AuthProvider hydrating={hydrating}>
        <QueryProvider initialState={initialState}>
          <ToastProvider>
            <I18nProvider hydrating={hydrating}>{children}</I18nProvider>
          </ToastProvider>
        </QueryProvider>
      </AuthProvider>
    </ThemeProvider>
  );
}
