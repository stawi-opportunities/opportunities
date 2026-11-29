import { StrictMode, type ComponentType, Suspense } from 'react';
import { createRoot } from 'react-dom/client';
import { AppProviders } from '@/providers/AppProviders';
import { ErrorBoundary } from '@/components/common/ErrorBoundary';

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

async function hydrate(island: Island, el: HTMLElement) {
  const mod = await island.component();
  const Component = mod.default;
  createRoot(el).render(
    <StrictMode>
      <AppProviders>
        <ErrorBoundary>
          <Suspense fallback={null}>
            <Component />
          </Suspense>
        </ErrorBoundary>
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
