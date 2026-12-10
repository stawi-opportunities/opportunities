// All list state lives in the URL, so every view can be shared, bookmarked
// and reached with Back/Forward.
// Relative imports only: the Pages Functions import this file directly.
import type { SearchParams } from '../../types/search';
import { isAfricanCountry } from '../../constants/countries';

export const FILTER_KEYS = [
  'country',
  'employment_type',
  'remote_type',
  'seniority',
  'category',
] as const;
export type FilterKey = (typeof FILTER_KEYS)[number];

export interface ListingState {
  q: string;
  /** Free-text "where" (city, region); folded into the query. */
  l: string;
  filters: Partial<Record<FilterKey, string>>;
  sort: NonNullable<SearchParams['sort']>;
  /** Page number shown to people (the API pages by cursor, not offset). */
  page: number;
  /** Opaque keyset cursor for this page from the API; '' is the first page. */
  cursor: string;
}

const SORTS = new Set(['relevance', 'recent', 'closing_soon', 'quality', 'salary_high']);

/** Highest page number a URL can claim; anything above is shown as this. */
export const MAX_PAGE = 500;

export function readState(
  search: string,
  fixed: Partial<Record<FilterKey, string>> = {}
): ListingState {
  const p = new URLSearchParams(search);
  const filters: ListingState['filters'] = {};
  for (const k of FILTER_KEYS) {
    const v = fixed[k] ?? p.get(k)?.trim();
    if (v) filters[k] = k === 'country' ? v.toUpperCase() : v;
  }
  const q = p.get('q')?.trim() ?? '';
  const rawSort = p.get('sort') ?? '';
  const sort = (SORTS.has(rawSort) ? rawSort : q ? 'relevance' : 'recent') as ListingState['sort'];
  // A page past the first is only addressable with the cursor the API gave
  // for it; a bare ?page=N (no cursor) means the first page.
  const cursor = p.get('cursor')?.trim() ?? '';
  const n = Number.parseInt(p.get('page') ?? '', 10);
  return {
    q,
    l: p.get('l')?.trim() ?? '',
    filters,
    sort,
    cursor,
    page: cursor ? (Number.isFinite(n) && n >= 2 ? Math.min(n, MAX_PAGE) : 2) : 1,
  };
}

/**
 * The query params a list page reads, in a fixed order with the same
 * normalisation as readState: the server renders from this and keys its
 * edge cache on it, so utm_* and other noise share one entry while every
 * param that changes the results (q, l, sort, filters, kind, cursor) does
 * not.
 */
export function islandQuery(search: string): string {
  const p = new URLSearchParams(search);
  const out = new URLSearchParams();
  for (const k of ['q', 'l', 'sort', 'kind', ...FILTER_KEYS] as const) {
    const v = p.get(k)?.trim();
    if (v) out.set(k, v);
  }
  const s = readState(search);
  if (s.cursor) {
    out.set('cursor', s.cursor);
    out.set('page', String(s.page));
  }
  const qs = out.toString();
  return qs ? `?${qs}` : '';
}

/** Query string for a state, leaving out defaults and the page's fixed filters. */
export function writeState(
  s: ListingState,
  fixed: Partial<Record<FilterKey, string>> = {}
): string {
  const p = new URLSearchParams();
  if (s.q) p.set('q', s.q);
  if (s.l) p.set('l', s.l);
  for (const k of FILTER_KEYS) {
    const v = s.filters[k];
    if (v && fixed[k] === undefined) p.set(k, v);
  }
  const defaultSort = s.q ? 'relevance' : 'recent';
  if (s.sort !== defaultSort) p.set('sort', s.sort);
  if (s.cursor) {
    p.set('cursor', s.cursor);
    p.set('page', String(s.page));
  }
  const qs = p.toString();
  return qs ? `?${qs}` : '';
}

export function activeFilterCount(
  s: ListingState,
  fixed: Partial<Record<FilterKey, string>> = {}
): number {
  return FILTER_KEYS.filter((k) => s.filters[k] && fixed[k] === undefined).length;
}

/**
 * Category key from a /categories/<slug>/ path: undefined when the path has
 * no slug, null when the slug cannot be a category (bad percent-encoding or
 * characters no category key uses), so the server can answer 404.
 */
export function categorySlugFromPath(pathname: string): string | null | undefined {
  const m = pathname.match(/^\/categories\/([^/]+)\/?$/);
  if (!m) return undefined;
  let slug: string;
  try {
    slug = decodeURIComponent(m[1]!);
  } catch {
    return null;
  }
  return /^[a-z0-9][a-z0-9_-]{0,63}$/i.test(slug) ? slug.toLowerCase() : null;
}

/**
 * The state as hidden form fields (name, value), leaving out `omit` and the
 * page position: a plain GET form (search, sort) then keeps the filters and
 * sort it does not edit, with or without JavaScript.
 */
export function hiddenParams(
  s: ListingState,
  fixed: Partial<Record<FilterKey, string>> = {},
  omit: string[] = []
): [string, string][] {
  const p = new URLSearchParams(writeState({ ...s, cursor: '', page: 1 }, fixed));
  return [...p.entries()].filter(([k]) => !omit.includes(k));
}

/**
 * The visitor-country bucket the default listing is ordered by, from a
 * CF-IPCountry value: the code for an African country, '' for anything else
 * (another country, Cloudflare's XX unknown and T1 Tor, malformed input),
 * which gets the generic Africa-first order. One bucket per African country
 * plus one shared bucket keeps the edge cache effective. The API applies the
 * same rule (nearBucket, apps/api/cmd/local_first.go).
 */
export function nearBucket(raw: string | null | undefined): string {
  const cc = (raw ?? '').trim().toUpperCase();
  return /^[A-Z]{2}$/.test(cc) && isAfricanCountry(cc) ? cc : '';
}

/**
 * The unfiltered newest-first listing (any page of it): the one the API
 * orders by the visitor's country, then Africa. Any query, filter (fixed
 * filters included) or other sort keeps its exact order.
 */
export function isDefaultListing(s: ListingState): boolean {
  return !s.q && !s.l && s.sort === 'recent' && FILTER_KEYS.every((k) => !s.filters[k]);
}
