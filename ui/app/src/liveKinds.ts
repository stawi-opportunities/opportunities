import { statsSummary } from '@/api/search';
import { KINDS } from '@design/kinds';

/**
 * Which listing types (scholarships, tenders, funding, deals) have live
 * listings. Hugo marks every place a type is promoted with
 * data-kind-promo="<kind>" (home "More than jobs", /categories/, footer);
 * CSS hides them unless html[data-live-kinds] names the kind, so an empty
 * vertical is never advertised, and it comes back by itself once it has
 * listings. head.html applies the cached answer before first paint.
 */
export const LIVE_KINDS_KEY = 'stawi.liveKinds';
export const LIVE_KINDS_ATTR = 'data-live-kinds';
/** Counts change slowly: ask the API at most this often per visitor. */
export const LIVE_KINDS_TTL_MS = 60 * 60 * 1000;

interface Cached {
  kinds: string[];
  at: number;
}

function read(now: number): string[] | null {
  try {
    const c = JSON.parse(localStorage.getItem(LIVE_KINDS_KEY) ?? 'null') as Cached | null;
    if (!c || !Array.isArray(c.kinds) || typeof c.at !== 'number') return null;
    return now - c.at < LIVE_KINDS_TTL_MS ? c.kinds : null;
  } catch {
    return null;
  }
}

/**
 * Kinds with at least one live listing, from GET /api/stats kinds, plus
 * "any" when one of them is not jobs (the "More than jobs" sections).
 */
export function liveKinds(counts: Record<string, number>): string[] {
  const kinds = Object.entries(counts)
    .filter(([k, n]) => KNOWN.has(k) && n > 0)
    .map(([k]) => k)
    .sort();
  return kinds.some((k) => k !== 'job') ? [...kinds, 'any'] : kinds;
}

/** The listing types the site has pages (and CSS reveal rules) for. */
const KNOWN = new Set<string>(KINDS.map((k) => k.kind));

/** The live kinds the page was marked with, or null before an answer. */
export function pageLiveKinds(): string[] | null {
  if (typeof document === 'undefined') return null;
  const v = document.documentElement.getAttribute(LIVE_KINDS_ATTR);
  return v === null ? null : v.split(' ').filter(Boolean);
}

export function applyLiveKinds(kinds: string[]) {
  document.documentElement.setAttribute(LIVE_KINDS_ATTR, kinds.join(' '));
}

/**
 * Applies the cached answer, or asks the API when it is stale. Does nothing
 * on pages that promote no listing type. A failed request leaves the page as
 * it is (promotions stay hidden unless a cached answer showed them).
 */
export async function syncLiveKinds(
  fetchCounts: () => Promise<Record<string, number> | undefined> = async () =>
    (await statsSummary()).kinds,
  now: number = Date.now()
): Promise<void> {
  if (!document.querySelector('[data-kind-promo]')) return;
  const cached = read(now);
  if (cached) {
    applyLiveKinds(cached);
    return;
  }
  try {
    const counts = await fetchCounts();
    // An API without the counts (older deploy, cached body) is no answer.
    if (!counts) return;
    const kinds = liveKinds(counts);
    applyLiveKinds(kinds);
    try {
      localStorage.setItem(LIVE_KINDS_KEY, JSON.stringify({ kinds, at: now } satisfies Cached));
    } catch {
      /* storage blocked: ask again next page */
    }
  } catch {
    /* offline or API down: keep what the page shows */
  }
}
