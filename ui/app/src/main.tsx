import { StrictMode, type ComponentType, Suspense, useEffect } from 'react';
import { createRoot } from 'react-dom/client';
import { AppProviders } from '@/providers/AppProviders';
import { ErrorBoundary } from '@/components/common/ErrorBoundary';
import { IslandProvider } from '@/ssr/island';
import type { DehydratedState } from '@tanstack/react-query';

// Every island is a [id ΓåÆ component] pair. Only the components whose mount
// target exists on the page get rendered. Components are lazy-imported so
// a page that only uses <Nav> doesn't pay for <Onboarding>'s form library.

type Island = {
  id: string;
  component: () => Promise<{ default: ComponentType<unknown> }>;
};

const islands: Island[] = [
  { id: 'mount-nav', component: () => import('@/components/Nav') },
  { id: 'mount-home-redirect', component: () => import('@/components/HomeRedirect') },
  { id: 'mount-home-cta', component: () => import('@/components/HomeCta') },
  { id: 'mount-home-live-jobs', component: () => import('@/components/HomeLiveJobs') },
  { id: 'mount-home-stats', component: () => import('@/components/HomeStatsBand') },
  { id: 'mount-pricing-login', component: () => import('@/components/PricingLoginCta') },
  // All five opportunity kinds share the same React island; the kind is
  // derived from window.location.pathname inside OpportunityDetail.
  { id: 'mount-job-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-scholarship-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-tender-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-deal-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-funding-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-search', component: () => import('@/components/Search') },
  { id: 'mount-job-list', component: () => import('@/components/JobList') },
  { id: 'mount-locale-shard', component: () => import('@/components/LocaleShard') },
  { id: 'mount-signup-cta', component: () => import('@/components/SignupCta') },
  { id: 'mount-category-index', component: () => import('@/components/CategoryIndex') },
  { id: 'mount-category-page', component: () => import('@/components/CategoryPage') },
  { id: 'mount-dashboard', component: () => import('@/pages/Dashboard') },
  { id: 'mount-onboarding', component: () => import('@/pages/Onboarding') },
  { id: 'mount-auth-callback', component: () => import('@/components/AuthCallback') },
  { id: 'mount-login', component: () => import('@/components/LoginRedirect') },
  { id: 'mount-footer', component: () => import('@/components/Footer') },
  { id: 'mount-get-started-cta', component: () => import('@/components/GetStartedCta') },
  { id: 'mount-scroll-top', component: () => import('@/components/common/ScrollToTop') },
  { id: 'mount-skip-to-content', component: () => import('@/components/common/SkipToContent') },
];

/** Marks the mount once React has committed (server-rendered markup looks
 *  the same before and after, so tests and tooling need a signal). */
function MarkReady({ el }: { el: HTMLElement }) {
  useEffect(() => {
    el.setAttribute('data-island-ready', '');
  }, [el]);
  return null;
}

/** Query state a Pages Function rendered this island with, if any. */
function serverState(id: string): DehydratedState | undefined {
  const el = document.getElementById(`ssr-state-${id}`);
  if (!el?.textContent) return undefined;
  try {
    const state = JSON.parse(el.textContent) as DehydratedState;
    // The page may have come from the edge cache: count the data as fetched
    // now, so the island does not refetch (and re-layout) on first paint.
    const now = Date.now();
    for (const q of state.queries) q.state.dataUpdatedAt = now;
    return state;
  } catch {
    return undefined;
  }
}

async function hydrate(island: Island, el: HTMLElement) {
  const mod = await island.component();
  const Component = mod.default;
  const env = {
    pathname: window.location.pathname,
    search: window.location.search,
    dataset: { ...el.dataset },
  };
  // Server-rendered islands: the first client render reuses the server's
  // data, so it paints the same markup and nothing shifts.
  createRoot(el).render(
    <StrictMode>
      <AppProviders initialState={serverState(island.id)}>
        <IslandProvider value={env}>
          <ErrorBoundary>
            <Suspense fallback={null}>
              <Component />
              <MarkReady el={el} />
            </Suspense>
          </ErrorBoundary>
        </IslandProvider>
      </AppProviders>
    </StrictMode>
  );
}

function boot() {
  for (const island of islands) {
    const el = document.getElementById(island.id);
    if (el) void hydrate(island, el);
  }
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', boot);
} else {
  boot();
}
