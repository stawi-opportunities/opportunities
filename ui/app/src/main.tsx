import type { ComponentType } from 'react';
import { mountIsland } from '@/ssr/mount';

// Every island is a [id ΓåÆ component] pair. Only the components whose mount
// target exists on the page get rendered. Components are lazy-imported so
// a page that only uses <Nav> doesn't pay for <Onboarding>'s form library.

type Island = {
  id: string;
  component: () => Promise<{ default: ComponentType<unknown> }>;
};

const islands: Island[] = [
  { id: 'mount-account', component: () => import('@/components/AccountIsland') },
  { id: 'mount-home-redirect', component: () => import('@/components/HomeRedirect') },
  { id: 'mount-home-live-jobs', component: () => import('@/components/HomeLiveJobs') },
  { id: 'mount-home-countries', component: () => import('@/components/HomeCountries') },
  { id: 'mount-pricing-login', component: () => import('@/components/PricingLoginCta') },
  // All five opportunity kinds share the same React island; the kind is
  // derived from window.location.pathname inside OpportunityDetail.
  { id: 'mount-job-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-scholarship-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-tender-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-deal-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-funding-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-dashboard', component: () => import('@/pages/Dashboard') },
  { id: 'mount-onboarding', component: () => import('@/pages/Onboarding') },
  { id: 'mount-post-job', component: () => import('@/pages/PostJob') },
  { id: 'mount-category-directory', component: () => import('@/components/CategoryDirectory') },
  // Every list page (jobs, search, country, category, other listing types).
  { id: 'mount-listing', component: () => import('@/components/listing/ListingBrowser') },
  { id: 'mount-auth-callback', component: () => import('@/components/AuthCallback') },
  { id: 'mount-login', component: () => import('@/components/LoginRedirect') },
  // /pay/ — Paddle's payment link page: Paddle.js card checkout overlay.
  { id: 'mount-paddle-pay', component: () => import('@/components/PaddlePay') },
];

async function hydrate(island: Island, el: HTMLElement) {
  const mod = await island.component();
  mountIsland(el, mod.default, island.id);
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
