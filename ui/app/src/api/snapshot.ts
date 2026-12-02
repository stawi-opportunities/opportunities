import { ApiError, jobsApiGet } from './client';
import type { OpportunitySnapshot } from '@/types/snapshot';

/** Loads the authoritative opportunity detail directly from PostgreSQL via API. */
export async function fetchSnapshot(slug: string): Promise<OpportunitySnapshot | null> {
  const early = takeEarly(slug);
  if (early) {
    try {
      const res = await early;
      // 404: unknown or hidden; 410: closed. Both read as "not here any more".
      if (res.status === 404 || res.status === 410) return null;
      if (res.ok) return (await res.json()) as OpportunitySnapshot;
    } catch {
      /* network blip: fall through to the normal request with retries */
    }
  }
  try {
    return await jobsApiGet<OpportunitySnapshot>(`/api/opportunities/${encodeURIComponent(slug)}`);
  } catch (error) {
    if (error instanceof ApiError && (error.status === 404 || error.status === 410)) return null;
    throw error;
  }
}

type EarlyWindow = Window & { __earlySnapshot?: { slug: string; res: Promise<Response> } };

/** The request the detail shell started before the bundle loaded (used once). */
function takeEarly(slug: string): Promise<Response> | null {
  if (typeof window === 'undefined') return null;
  const w = window as EarlyWindow;
  const e = w.__earlySnapshot;
  if (!e || e.slug !== slug) return null;
  delete w.__earlySnapshot;
  return e.res;
}
