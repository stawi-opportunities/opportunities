import type { ComponentType } from 'react';
import { mountIsland } from '@/ssr/mount';
import { optional, pageStarted, watchPageFiles } from '@/pageFiles';

// Every island is a [id ΓåÆ component] pair. Only the components whose mount
// target exists on the page get rendered. Components are lazy-imported so
// a page that only uses <Nav> doesn't pay for <Onboarding>'s form library.

type Island = {
  id: string;
  component: () => Promise<{ default: ComponentType<unknown> }>;
};

const islands: Island[] = [
  { id: 'mount-account', component: () => import('@/components/AccountIsland') },
  { id: 'mount-transparency', component: () => import('@/pages/Transparency') },
  { id: 'mount-home-redirect', component: () => import('@/components/HomeRedirect') },
  { id: 'mount-home-live-jobs', component: () => import('@/components/HomeLiveJobs') },
  { id: 'mount-pricing-login', component: () => import('@/components/PricingLoginCta') },
  // All five opportunity kinds share the same React island; the kind is
  // derived from window.location.pathname inside OpportunityDetail.
  { id: 'mount-job-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-scholarship-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-tender-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-deal-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-funding-detail', component: () => import('@/components/OpportunityDetail') },
  { id: 'mount-dashboard', component: () => import('@/pages/Dashboard') },
  { id: 'mount-hire-stories', component: () => import('@/components/HireStoriesPage') },
  { id: 'mount-fairness-report', component: () => import('@/components/FairnessReportPage') },
  { id: 'mount-onboarding', component: () => import('@/pages/Onboarding') },
  // The one-time WhatsApp step after a payment.
  { id: 'mount-whatsapp-step', component: () => import('@/components/whatsapp/WhatsAppStep') },
  { id: 'mount-post-job', component: () => import('@/pages/PostJob') },
  { id: 'mount-category-directory', component: () => import('@/components/CategoryDirectory') },
  // Every list page (jobs, search, country, category, other listing types).
  { id: 'mount-listing', component: () => import('@/components/listing/ListingBrowser') },
  { id: 'mount-auth-callback', component: () => import('@/components/AuthCallback') },
  { id: 'mount-login', component: () => import('@/components/LoginRedirect') },
];

async function hydrate(island: Island, el: HTMLElement, needed: boolean) {
  const load = island.component();
  const mod = await (needed ? load : optional(load));
  mountIsland(el, mod.default, island.id);
}

function boot() {
  // Promote only the listing types that have listings (footer, home, categories).
  optional(import('@/liveKinds')).then(
    (m) => m.syncLiveKinds(),
    () => undefined
  );
  // The sign-in return page uses up its one-time code as soon as its island
  // runs, so only that island's own failure may reload the page.
  const callback = document.getElementById('mount-auth-callback');
  const needed: Promise<void>[] = [];
  for (const island of islands) {
    const el = document.getElementById(island.id);
    if (!el) continue;
    const isNeeded = !callback || el === callback;
    const done = hydrate(island, el, isNeeded);
    done.catch((err: unknown) => console.error('could not start', island.id, err));
    if (isNeeded) needed.push(done);
  }
  Promise.all(needed).then(pageStarted, () => undefined);
}

watchPageFiles();
if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', boot);
} else {
  boot();
}
