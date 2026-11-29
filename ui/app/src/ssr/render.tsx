// Server rendering of list islands, run inside the Cloudflare Pages
// Functions (functions/_lib/lists.ts). It renders the real island
// components with the data the Function fetched, so the markup is exactly
// what the browser renders first (no layout shift when the island mounts),
// and returns the query state the browser seeds itself with (main.tsx).
// Nothing here may touch window/document: components read the URL and the
// mount's data-* through IslandProvider.

import type { ReactElement } from 'react';
import { renderToString } from 'react-dom/server';
import {
  QueryClient,
  QueryClientProvider,
  dehydrate,
  type DehydratedState,
} from '@tanstack/react-query';
import { I18nProvider } from '@/i18n/I18nProvider';
import { ServerAuthProvider } from '@/providers/AuthProvider';
import { IslandProvider, type IslandEnv } from '@/ssr/island';
import JobList, { listSearchParams } from '@/components/JobList';
import CategoryPage, {
  categoriesKey,
  categoryJobsKey,
  categoryRoute,
} from '@/components/CategoryPage';
import LocaleShard, { shardLanguages } from '@/components/LocaleShard';
import { buildFeedParams, feedKey } from '@/components/Cascade';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { kindRoute } from '@/utils/opportunityHref';
import { trailFromSearch, currentCursor } from '@/utils/cursorTrail';

export type { IslandEnv };

/** An API request the island will make on first render. */
export interface Need {
  key: readonly unknown[];
  path: string;
  params: Record<string, string>;
}

export interface Rendered {
  html: string;
  state: DehydratedState;
}

function strings(o: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(o))
    if (v !== undefined && v !== null && v !== '') out[k] = String(v);
  return out;
}

function render(
  env: IslandEnv,
  node: ReactElement,
  data: [readonly unknown[], unknown][]
): Rendered {
  const client = new QueryClient({
    defaultOptions: { queries: { staleTime: Infinity, retry: false } },
  });
  for (const [key, value] of data) client.setQueryData(key, value);
  const html = renderToString(
    <QueryClientProvider client={client}>
      <ServerAuthProvider>
        <I18nProvider>
          <IslandProvider value={env}>{node}</IslandProvider>
        </I18nProvider>
      </ServerAuthProvider>
    </QueryClientProvider>
  );
  return { html, state: dehydrate(client) };
}

// ---- /jobs/, /scholarships/, /tenders/, /deals/, /funding/ (JobList) -------

export function jobListNeeds(env: IslandEnv): Need[] {
  const kind = kindRoute(env.dataset.kind).kind;
  const params = listSearchParams(kind, currentCursor(trailFromSearch(env.search)));
  return [
    {
      key: QUERY_KEYS.SEARCH(params as Record<string, unknown>),
      path: '/api/search',
      params: strings(params as Record<string, unknown>),
    },
  ];
}

export function renderJobList(env: IslandEnv, data: unknown[]): Rendered {
  return render(
    env,
    <JobList />,
    jobListNeeds(env).map((n, i) => [n.key, data[i]])
  );
}

// ---- /categories/<slug>/ (CategoryPage) -----------------------------------

export function categoryNeeds(env: IslandEnv): Need[] {
  const { slug, kind } = categoryRoute(env.pathname, env.search);
  if (!slug) return [];
  return [
    {
      key: categoryJobsKey(slug, kind, undefined, 'recent'),
      path: `/api/categories/${encodeURIComponent(slug)}/opportunities`,
      params: strings({ limit: 25, sort: 'recent', kind }),
    },
    { key: categoriesKey(kind), path: '/api/categories', params: strings({ kind }) },
  ];
}

export function renderCategory(env: IslandEnv, data: unknown[]): Rendered {
  return render(
    env,
    <CategoryPage />,
    categoryNeeds(env).map((n, i) => [n.key, data[i]])
  );
}

// ---- /l/<cc>/ (LocaleShard -> Cascade), anonymous visitor -----------------

export function shardNeeds(env: IslandEnv): Need[] {
  const country = (env.dataset.localeCountry ?? '').toUpperCase();
  if (!country) return [];
  const params = buildFeedParams({
    filters: { sort: 'recent' },
    tierLimit: 25,
    country,
    languages: shardLanguages(env.dataset.localeLanguages ?? ''),
    preferredCountries: [],
    preferredLanguages: [],
  });
  return [
    { key: feedKey(params), path: '/api/feed', params: strings(params as Record<string, unknown>) },
  ];
}

export function renderShard(env: IslandEnv, data: unknown[]): Rendered {
  return render(
    env,
    <LocaleShard />,
    shardNeeds(env).map((n, i) => [n.key, data[i]])
  );
}
