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
import { IslandProvider, ServerIslandFrame, type IslandEnv } from '@/ssr/island';
import ListingIsland, { listingFirstRequest } from '@/components/listing/ListingBrowser';
import HomeLiveJobs, { freshKey } from '@/components/HomeLiveJobs';
import type { FreshDraw } from '@/utils/freshJobs';
import { QUERY_KEYS } from '@/constants/queryKeys';

export type { IslandEnv };
export { listingHeading } from '@/components/listing/ListingBrowser';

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
        <I18nProvider initialLang="en">
          <IslandProvider value={env}>
            <ServerIslandFrame>{node}</ServerIslandFrame>
          </IslandProvider>
        </I18nProvider>
      </ServerAuthProvider>
    </QueryClientProvider>
  );
  return { html, state: dehydrate(client) };
}

// ---- Every list page: /jobs/ and each listing type, /categories/<slug>/,
// /l/<cc>/. One island (ListingBrowser, mount #mount-listing) and one first
// request (/api/search), so all three specs share these two functions. ------

export function listingNeeds(env: IslandEnv): Need[] {
  const params = listingFirstRequest(env);
  return [
    {
      key: QUERY_KEYS.SEARCH(params as Record<string, unknown>),
      path: '/api/search',
      params: strings(params as Record<string, unknown>),
    },
  ];
}

export function renderListing(env: IslandEnv, data: unknown[]): Rendered {
  return render(
    env,
    <ListingIsland />,
    listingNeeds(env).map((n, i) => [n.key, data[i]])
  );
}

// Names the Functions import (entry.d.ts): every list page renders the same island.
export const jobListNeeds = listingNeeds;
export const renderJobList = renderListing;
export const categoryNeeds = listingNeeds;
export const renderCategory = renderListing;
export const shardNeeds = listingNeeds;
export const renderShard = renderListing;

// ---- Home: the fresh jobs, drawn per visit (functions/_lib/home.ts). ------

export { drawFresh, freshParams } from '@/utils/freshJobs';

export function renderHome(env: IslandEnv, draw: FreshDraw): Rendered {
  return render(env, <HomeLiveJobs />, [[freshKey(env.dataset.country), draw]]);
}
