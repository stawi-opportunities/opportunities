import type { SearchResult } from '@/types/search';
import { jobsApiGet } from './client';

/**
 * GET /api/opportunities/{slug}/related. Newer APIs answer two lists:
 * `similar` (embedding neighbours above a quality floor) and `same_company`.
 * Older ones answer a single `results` list, read as `similar`.
 */
export type RelatedResponse = {
  source_slug: string;
  count?: number;
  similar?: SearchResult[];
  same_company?: SearchResult[];
  /** Pre-split APIs: one similar list. */
  results?: SearchResult[];
};

export interface Related {
  similar: SearchResult[];
  sameCompany: SearchResult[];
}

const NONE: Related = { similar: [], sameCompany: [] };

/** Both lists, each without the page's own listing; a job in both stays in "same company". */
export function splitRelated(data: RelatedResponse | null | undefined, slug: string): Related {
  if (!data) return NONE;
  const list = (v: unknown) => (Array.isArray(v) ? (v as SearchResult[]) : []);
  const sameCompany = list(data.same_company).filter((r) => r?.slug && r.slug !== slug);
  const taken = new Set(sameCompany.map((r) => r.slug));
  const similar = list(data.similar ?? data.results).filter(
    (r) => r?.slug && r.slug !== slug && !taken.has(r.slug)
  );
  return { similar, sameCompany };
}

/**
 * Related listings from the discovery API origin (site-params apiURL), not
 * the site origin: the site has no /opportunities/api/* route. One request
 * for both lists; the rails are decorative, so any failure renders nothing.
 */
export async function fetchRelated(slug: string, limit = 8): Promise<Related> {
  try {
    const data = await jobsApiGet<RelatedResponse>(
      `/api/opportunities/${encodeURIComponent(slug)}/related`,
      { limit }
    );
    return splitRelated(data, slug);
  } catch {
    return NONE;
  }
}
