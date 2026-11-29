import type { SearchResult } from '@/types/search';
import { jobsApiGet } from './client';

export type RelatedResponse = {
  source_slug: string;
  count: number;
  results: SearchResult[];
};

/**
 * GET {apiURL}/api/opportunities/{slug}/related — similar listings.
 * Goes to the discovery API origin (site-params apiURL), not the site
 * origin: the site has no /opportunities/api/* route. The rail is
 * decorative, so any failure renders as "no related jobs".
 */
export async function fetchRelated(slug: string, limit = 8): Promise<SearchResult[]> {
  try {
    const data = await jobsApiGet<RelatedResponse>(
      `/api/opportunities/${encodeURIComponent(slug)}/related`,
      { limit }
    );
    return Array.isArray(data.results) ? data.results : [];
  } catch {
    return [];
  }
}
