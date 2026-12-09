import { useCallback, useEffect, useId, useMemo, useRef, useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { searchJobs } from '@/api/search';
import { QUERY_KEYS } from '@/constants/queryKeys';
import type { FacetEntry, Facets, SearchParams } from '@/types/search';
import { JobRow } from '@/components/JobRow';
import { ListPagination } from '@/components/ui/ListPagination';
import { Sheet } from '@/components/ui/Sheet';
import { EmptyState, ErrorState, SkeletonRows } from '@/components/ui/States';
import { employmentTypeLabel, enumKey, remoteTypeLabel, seniorityLabel } from '@/utils/labels';
import { categoryLabel } from '@/utils/format';
import { countryName } from '@/utils/listing';
import { isAfricanCountry } from '@/constants/countries';
import { KINDS, kindMeta, type KindMeta } from '@design/kinds';
import { useIsland, type IslandEnv } from '@/ssr/island';
import { ExternalBoardLinks } from '@/components/external/ExternalBoardLinks';
import {
  activeFilterCount,
  FILTER_KEYS,
  readState,
  writeState,
  type FilterKey,
  type ListingState,
  hiddenParams,
  categorySlugFromPath,
} from './listingState';

// Matches the request list pages preload in <head> (content front matter
// preloadAPI), so the first page is fetched once, while the HTML parses.
export const PAGE_SIZE = 25;
/** Below this many job results, offer the search on other job boards too. */
export const FEW_RESULTS = 10;

export interface ListingBrowserProps {
  /** Listing type; default job. */
  kind?: string;
  /** Filters this page always applies (a country page, a category page). */
  fixed?: Partial<Record<FilterKey, string>>;
  /** Show the what/where search bar above the list. */
  showSearch?: boolean;
  /** Text typed into the pre-hydration form before the island mounted. */
  typed?: { q: string; l: string };
  /** The page's query string and path (from the island environment, so SSR works). */
  search?: string;
  pathname?: string;
}

/** The /api/search request for a list state: one definition for the island and the server renderer. */
export function searchParamsFor(kind: string, state: ListingState): SearchParams {
  const q = [state.q, state.l].filter(Boolean).join(' ') || undefined;
  return {
    kind,
    q,
    ...state.filters,
    sort: state.sort,
    limit: PAGE_SIZE,
    cursor: state.cursor || undefined,
  };
}

const GROUPS: { key: FilterKey; label: string; option: (v: string) => string }[] = [
  { key: 'country', label: 'Country', option: countryName },
  { key: 'category', label: 'Category', option: categoryLabel },
  { key: 'employment_type', label: 'Job type', option: employmentTypeLabel },
  { key: 'remote_type', label: 'Work style', option: remoteTypeLabel },
  { key: 'seniority', label: 'Level', option: seniorityLabel },
];

const SORT_LABELS: Record<ListingState['sort'], string> = {
  relevance: 'Best match',
  recent: 'Newest',
  closing_soon: 'Closing soon',
  quality: 'Most complete',
  salary_high: 'Highest pay',
};

interface FeaturedCategory {
  mono: string;
  title: string;
  org: string;
  loc: string;
  q: string;
}

const FEATURED_BY_KIND: Record<string, FeaturedCategory[]> = {
  tender: [
    {
      mono: 'C',
      title: 'Construction & Civil Works',
      org: 'Roads, Buildings & Infrastructure',
      loc: 'Uganda, Kenya, Nigeria, South Africa',
      q: 'construction',
    },
    {
      mono: 'I',
      title: 'IT, Telecoms & Software',
      org: 'Systems, Hardware & Connectivity',
      loc: 'East & West Africa',
      q: 'software',
    },
    {
      mono: 'M',
      title: 'Medical & Lab Supplies',
      org: 'Hospital Equipment & Pharmaceuticals',
      loc: 'Uganda, Kenya, Tanzania',
      q: 'medical',
    },
    {
      mono: 'A',
      title: 'Consultancy & Advisory',
      org: 'Audits, Research & Evaluations',
      loc: 'Africa & Remote',
      q: 'consultancy',
    },
    {
      mono: 'L',
      title: 'Logistics, Fleet & Fuel',
      org: 'Transport, Vehicles & Warehousing',
      loc: 'Uganda, Kenya, Nigeria',
      q: 'transport',
    },
    {
      mono: 'S',
      title: 'Office & General Supplies',
      org: 'Stationery, Furniture & Printing',
      loc: 'Kampala, Nairobi, Lagos, Accra',
      q: 'supplies',
    },
  ],
  scholarship: [
    {
      mono: 'U',
      title: 'Undergraduate Scholarships',
      org: 'University Tuition & Bursaries',
      loc: 'Africa & International',
      q: 'undergraduate',
    },
    {
      mono: 'M',
      title: 'Masters & Postgraduate',
      org: 'Fully Funded & Partial Fellowships',
      loc: 'UK, Europe, US & Africa',
      q: 'masters',
    },
    {
      mono: 'P',
      title: 'PhD & Research Fellowships',
      org: 'Doctoral & Academic Grants',
      loc: 'Global & Regional',
      q: 'phd',
    },
    {
      mono: 'S',
      title: 'STEM, Tech & Engineering',
      org: 'Science, Computing & Innovation',
      loc: 'Africa & Global',
      q: 'engineering',
    },
    {
      mono: 'H',
      title: 'Health, Medicine & Nursing',
      org: 'Clinical & Public Health Training',
      loc: 'East & Southern Africa',
      q: 'health',
    },
    {
      mono: 'W',
      title: 'Women in Leadership & Business',
      org: 'MBA, Executive & Leadership Awards',
      loc: 'Pan-African & Global',
      q: 'leadership',
    },
  ],
  funding: [
    {
      mono: 'G',
      title: 'SME & Startup Grants',
      org: 'Non-Dilutive Seed & Growth Funding',
      loc: 'Uganda, Kenya, Nigeria, Ghana',
      q: 'grant',
    },
    {
      mono: 'A',
      title: 'Agriculture & Agribusiness',
      org: 'Climate-Smart & Value Chain Funds',
      loc: 'East & West Africa',
      q: 'agriculture',
    },
    {
      mono: 'C',
      title: 'Climate, Green & Clean Energy',
      org: 'Solar, Sustainability & Conservation',
      loc: 'Pan-African',
      q: 'climate',
    },
    {
      mono: 'N',
      title: 'NGO & Community Development',
      org: 'Social Impact & Civil Society Grants',
      loc: 'Uganda, Kenya, Tanzania, Nigeria',
      q: 'community',
    },
    {
      mono: 'T',
      title: 'Tech, AI & Digital Innovation',
      org: 'Accelerators & Venture Challenges',
      loc: 'Africa & Remote',
      q: 'innovation',
    },
    {
      mono: 'W',
      title: 'Women & Youth Enterprise',
      org: 'Inclusive Business & Micro-Grants',
      loc: 'Sub-Saharan Africa',
      q: 'women',
    },
  ],
  deal: [
    {
      mono: 'T',
      title: 'Software & Cloud Credits',
      org: 'SaaS Discounts & Startup Perks',
      loc: 'Online · Africa',
      q: 'software',
    },
    {
      mono: 'L',
      title: 'Training & Certification Deals',
      org: 'Discounted Courses & Bootcamps',
      loc: 'Online & Local',
      q: 'training',
    },
    {
      mono: 'B',
      title: 'Business & Workspace Tools',
      org: 'Accounting, Legal & Coworking Offers',
      loc: 'Kampala, Nairobi, Lagos',
      q: 'business',
    },
    {
      mono: 'E',
      title: 'Electronics & Work Gear',
      org: 'Laptops, Phones & Office Equipment',
      loc: 'Uganda, Kenya, Nigeria',
      q: 'laptop',
    },
  ],
};

/**
 * The one list used by /jobs/, /search/, country, category and every other
 * listing type: search bar, filters (sidebar from lg, a sheet on phones),
 * removable filter chips, results, numbered pages, and every state.
 */
export function ListingBrowser({
  kind = 'job',
  fixed = {},
  showSearch = true,
  typed,
  search = '',
  pathname = '/',
}: ListingBrowserProps) {
  const meta = kindMeta(kind);
  // A page's fixed filters never change after mount.
  const [fixedStable] = useState(fixed);
  const [state, setState] = useState<ListingState>(() => readState(search, fixedStable));
  const [sheetOpen, setSheetOpen] = useState(false);
  const resultsRef = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    const onPop = () => setState(readState(window.location.search, fixedStable));
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, [fixedStable]);

  const stateRef = useRef(state);
  stateRef.current = state;
  const update = useCallback(
    (next: Partial<ListingState>, opts: { push?: boolean; scroll?: boolean } = {}) => {
      // History is written outside the state updater (updaters may run twice).
      const s = { ...stateRef.current, ...next };
      if (next.page === 1) s.cursor = '';
      stateRef.current = s;
      const url = window.location.pathname + writeState(s, fixedStable);
      if (opts.push) window.history.pushState({}, '', url);
      else window.history.replaceState({}, '', url);
      setState(s);
      if (opts.scroll) {
        requestAnimationFrame(() => {
          resultsRef.current?.scrollIntoView({ block: 'start' });
          resultsRef.current?.focus({ preventScroll: true });
        });
      }
    },
    [fixedStable]
  );

  const setFilter = (key: FilterKey, value: string | undefined) =>
    update({ filters: { ...state.filters, [key]: value }, page: 1 });

  const clearFilters = () => {
    const filters: ListingState['filters'] = {};
    for (const k of FILTER_KEYS) if (fixedStable[k]) filters[k] = fixedStable[k];
    update({ filters, page: 1 });
  };

  const params = useMemo<SearchParams>(() => searchParamsFor(meta.kind, state), [state, meta.kind]);

  const query = useQuery({
    queryKey: QUERY_KEYS.SEARCH(params as Record<string, unknown>),
    queryFn: () => searchJobs(params),
    staleTime: 60_000,
    placeholderData: (prev) => prev,
  });

  const total = query.data?.total ?? query.data?.results.length ?? 0;
  const results = query.data?.results ?? [];
  const groups = useMemo(
    () => buildGroups(query.data?.facets, state, fixedStable),
    [query.data?.facets, state, fixedStable]
  );
  const filterCount = activeFilterCount(state, fixedStable);
  const firstLoad = query.isLoading && !query.data;

  // Cursors walked this session, by page number, so Previous can step back.
  const trail = useRef(new Map<number, string>([[1, '']]));
  if (state.cursor) trail.current.set(state.page, state.cursor);

  // A stale or invalid cursor (old bookmark, expired keyset): first page.
  useEffect(() => {
    if (!state.cursor || query.isFetching) return;
    if (query.isError || (query.data && results.length === 0)) update({ page: 1 });
  }, [state.cursor, query.isError, query.isFetching, query.data, results.length, update]);

  // The API may cap the page size below what was asked; count pages by what it used.
  const pageSize = query.data?.limit || PAGE_SIZE;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const nextCursor = query.data?.cursor_next || '';
  const prevPage = state.page - 1;
  const prevCursor = prevPage >= 1 ? trail.current.get(prevPage) : undefined;
  const goNext = () => {
    if (!nextCursor) return;
    trail.current.set(state.page + 1, nextCursor);
    update({ page: state.page + 1, cursor: nextCursor }, { push: true, scroll: true });
  };
  // From a deep link with no history, Previous returns to the first page.
  const goPrev = () =>
    prevCursor
      ? update({ page: prevPage, cursor: prevCursor }, { push: true, scroll: true })
      : update({ page: 1 }, { push: true, scroll: true });
  const hrefFor = (page: number, cursor: string) =>
    pathname + writeState({ ...state, page, cursor }, fixedStable);
  // Real links for every filter change, so filters work without JavaScript.
  const filterHref = (key: FilterKey, value: string | undefined) =>
    pathname +
    writeState(
      { ...state, filters: { ...state.filters, [key]: value }, page: 1, cursor: '' },
      fixedStable
    );
  const refreshing = query.isFetching && !!query.data;

  const statusText = firstLoad
    ? `Loading ${meta.label.toLowerCase()}…`
    : query.isError
      ? ''
      : summary(total, meta, state);

  const featuredCategories =
    !state.q && !state.l && filterCount === 0 ? FEATURED_BY_KIND[meta.kind] : undefined;

  return (
    <div className="grid gap-8 lg:grid-cols-[16rem_minmax(0,1fr)] lg:gap-12">
      <aside className="hidden lg:block" aria-label="Filters">
        <div className="sticky top-24">
          <FilterGroups groups={groups} state={state} onChange={setFilter} hrefFor={filterHref} />
          {filterCount > 0 && (
            <button type="button" onClick={clearFilters} className="link mt-6 text-sm">
              Clear all filters
            </button>
          )}
        </div>
      </aside>

      <div className="min-w-0">
        {showSearch && (
          <SearchBar
            key={`${state.q}|${state.l}`}
            q={state.q || typed?.q || ''}
            l={state.l || typed?.l || ''}
            label={meta.label.toLowerCase()}
            action={pathname}
            hidden={hiddenParams(
              // A new query picks its own default sort; keep only a chosen one.
              state.sort === 'relevance' || state.sort === 'recent'
                ? { ...state, sort: 'recent', q: '' }
                : { ...state, q: '' },
              fixedStable,
              ['q', 'l']
            )}
            onSubmit={(q, l) =>
              update({ q, l, page: 1, sort: q ? 'relevance' : 'recent' }, { push: true })
            }
          />
        )}

        <div className={showSearch ? 'mt-5' : ''}>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              className="chip lg:hidden"
              onClick={() => setSheetOpen(true)}
              aria-haspopup="dialog"
            >
              <svg
                className="h-4 w-4"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                aria-hidden="true"
              >
                <path d="M4 6h16M7 12h10M10 18h4" />
              </svg>
              Filters{filterCount > 0 ? ` (${filterCount})` : ''}
            </button>
            {FILTER_KEYS.filter((k) => state.filters[k] && fixedStable[k] === undefined).map(
              (k) => (
                <a
                  key={k}
                  href={filterHref(k, undefined)}
                  className="chip"
                  onClick={(e) => {
                    e.preventDefault();
                    setFilter(k, undefined);
                  }}
                  aria-label={`Remove filter: ${GROUPS.find((g) => g.key === k)!.option(state.filters[k]!)}`}
                >
                  {GROUPS.find((g) => g.key === k)!.option(state.filters[k]!)}
                  <svg
                    className="h-3.5 w-3.5"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2.5"
                    strokeLinecap="round"
                    aria-hidden="true"
                  >
                    <path d="M6 6l12 12M18 6 6 18" />
                  </svg>
                </a>
              )
            )}
            <SortSelect
              value={state.sort}
              hasQuery={!!state.q}
              action={pathname}
              hidden={hiddenParams(state, fixedStable, ['sort'])}
              onChange={(sort) => update({ sort, page: 1 })}
            />
          </div>
        </div>

        <h2 ref={resultsRef} tabIndex={-1} className="sr-only">
          Results
        </h2>
        <p
          className="meta mt-5 min-h-[1.5rem] [overflow-wrap:anywhere]"
          role="status"
          aria-live="polite"
          data-testid="listing-status"
        >
          {statusText}
        </p>

        <div className="mt-2">
          {firstLoad && !featuredCategories && (
            <SkeletonRows count={8} label={`Loading ${meta.label.toLowerCase()}`} />
          )}

          {results.length === 0 && featuredCategories && (
            <ul className="[&>li:last-child]:border-b [&>li]:border-t [&>li]:border-b-0">
              {featuredCategories.map((item) => (
                <li key={item.q} className="border-b border-muted last:border-b-0">
                  <a
                    href={`${pathname}?q=${item.q}`}
                    onClick={(e) => {
                      e.preventDefault();
                      update({ q: item.q, page: 1, sort: 'relevance' }, { push: true });
                    }}
                    className="group grid grid-cols-[3rem_minmax(0,1fr)] items-start gap-x-4 gap-y-1 rounded-lg py-5 outline-offset-[-3px] sm:grid-cols-[3rem_minmax(0,1fr)_auto]"
                  >
                    <span
                      className="grid h-12 w-12 shrink-0 place-items-center rounded-leaf-sm bg-surface-muted text-lg font-bold text-brand-ink"
                      aria-hidden="true"
                    >
                      {item.mono}
                    </span>
                    <span className="min-w-0">
                      <span className="block break-words text-[1.0625rem] font-semibold leading-snug text-main [overflow-wrap:anywhere] group-hover:text-brand-ink group-hover:underline group-hover:underline-offset-[3px] sm:text-lg">
                        {item.title}
                      </span>
                      <span className="mt-0.5 block break-words text-sm text-secondary [overflow-wrap:anywhere]">
                        {item.org}
                      </span>
                    </span>
                    <span className="col-start-2 flex flex-wrap gap-x-3 text-sm text-secondary sm:col-start-3 sm:block sm:text-right">
                      <span className="block font-semibold text-main sm:whitespace-nowrap">
                        {item.loc}
                      </span>
                      <span className="block sm:whitespace-nowrap">Explore</span>
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          )}

          {query.isError && !query.data && !featuredCategories && (
            <ErrorState
              title={`We couldn't load ${meta.label.toLowerCase()} just now`}
              action={
                <button type="button" className="btn-primary" onClick={() => void query.refetch()}>
                  Try again
                </button>
              }
            >
              Check your connection and try again. Nothing you chose has been lost.
            </ErrorState>
          )}

          {query.data && results.length === 0 && !featuredCategories && (
            <NoResults
              meta={meta}
              state={state}
              fixed={fixedStable}
              onAllCountries={() => setFilter('country', undefined)}
              onClear={() =>
                update({ q: '', l: '', page: 1, sort: 'recent', filters: { ...fixedStable } })
              }
            />
          )}

          {results.length > 0 && (
            <ul
              className={
                (refreshing ? 'opacity-60 ' : '') +
                'transition-opacity [&>li:last-child]:border-b [&>li]:border-t [&>li]:border-b-0'
              }
              aria-busy={refreshing || undefined}
              data-testid="listing-results"
            >
              {results.map((r) => (
                <JobRow key={r.id || r.slug} result={r} showKind={meta.kind !== 'job'} />
              ))}
            </ul>
          )}

          {results.length > 0 && (
            <ListPagination
              className="mt-6 border-t border-muted pt-6"
              page={state.page}
              totalPages={Math.max(totalPages, state.page)}
              prevHref={
                state.page > 1
                  ? prevCursor
                    ? hrefFor(prevPage, prevCursor)
                    : hrefFor(1, '')
                  : undefined
              }
              nextHref={nextCursor ? hrefFor(state.page + 1, nextCursor) : undefined}
              onPrev={goPrev}
              onNext={goNext}
            />
          )}

          {meta.kind === 'job' && query.data && total < FEW_RESULTS && (
            <ExternalBoardLinks
              className="mt-6"
              q={state.q}
              town={state.l}
              countries={state.filters.country ? [state.filters.country] : []}
              placement={results.length === 0 ? 'search_empty' : 'search_results'}
            />
          )}
        </div>
      </div>

      <Sheet
        open={sheetOpen}
        onClose={() => setSheetOpen(false)}
        title="Filters"
        side="bottom"
        footer={
          <div className="flex items-center gap-3">
            {filterCount > 0 && (
              <button type="button" onClick={clearFilters} className="btn-ghost">
                Clear
              </button>
            )}
            <button
              type="button"
              className="btn-primary flex-1"
              onClick={() => setSheetOpen(false)}
            >
              {query.isFetching
                ? 'Updating…'
                : `Show ${total.toLocaleString()} ${total === 1 ? meta.singular : meta.label.toLowerCase()}`}
            </button>
          </div>
        }
      >
        <FilterGroups groups={groups} state={state} onChange={setFilter} hrefFor={filterHref} />
      </Sheet>
    </div>
  );
}

function summary(total: number, meta: KindMeta, state: ListingState): string {
  const noun = total === 1 ? meta.singular : meta.label.toLowerCase();
  const where = state.filters.country ? ` in ${countryName(state.filters.country)}` : '';
  if (total === 0)
    return state.q
      ? `No ${meta.label.toLowerCase()} match “${state.q}”${where}.`
      : `No ${meta.label.toLowerCase()}${where} yet.`;
  const n = total.toLocaleString();
  return state.q ? `${n} ${noun} for “${state.q}”${where}` : `${n} ${noun}${where}`;
}

interface Group {
  key: FilterKey;
  label: string;
  options: { value: string; label: string; count: number }[];
}

/** Facet groups with at least one option; variants like "full time" and "full_time" merge. */
export function buildGroups(
  facets: Facets | undefined,
  state: ListingState,
  fixed: Partial<Record<FilterKey, string>>
): Group[] {
  const out: Group[] = [];
  for (const g of GROUPS) {
    if (fixed[g.key] !== undefined) continue;
    const raw = (facets?.[g.key as keyof Facets] as FacetEntry[] | undefined) ?? [];
    const merged = new Map<string, { value: string; label: string; count: number; best: number }>();
    const normOf = (v: string) => (g.key === 'country' ? countryName(v).toLowerCase() : enumKey(v));
    for (const f of raw) {
      if (!f.key) continue;
      const norm = normOf(f.key);
      const label = g.option(f.key);
      const cur = merged.get(norm);
      if (!cur) merged.set(norm, { value: f.key, label, count: f.count, best: f.count });
      else {
        cur.count += f.count;
        if (f.count > cur.best) {
          cur.best = f.count;
          cur.value = f.key;
        }
      }
    }
    const selected = state.filters[g.key];
    const options = [...merged.values()]
      .filter((o) => o.count > 0)
      .sort(g.key === 'country' ? africaFirst : (a, b) => b.count - a.count);
    if (selected) {
      // The selected option leads its group (never hidden under "more"),
      // matched by the same key the spellings merge on.
      const i = options.findIndex(
        (o) => o.value === selected || normOf(o.value) === normOf(selected)
      );
      const [cur] = i >= 0 ? options.splice(i, 1) : [];
      options.unshift(
        cur
          ? { ...cur, value: selected }
          : { value: selected, label: g.option(selected), count: 0, best: 0 }
      );
    }
    if (options.length) out.push({ key: g.key, label: g.label, options });
  }
  return out;
}

/** Countries the facet always lists first, in this order, when they have listings. */
export const PINNED_COUNTRIES = ['KE', 'UG', 'TZ', 'RW', 'NG', 'GH', 'ZA', 'ET'];

/** African countries first (the pinned ones in order, then by count), then the rest by count. */
function africaFirst(a: { value: string; count: number }, b: { value: string; count: number }) {
  const rank = (code: string) => {
    const c = code.toUpperCase();
    const pin = PINNED_COUNTRIES.indexOf(c);
    if (pin >= 0) return pin;
    return isAfricanCountry(c) ? PINNED_COUNTRIES.length : PINNED_COUNTRIES.length + 1;
  };
  return rank(a.value) - rank(b.value) || b.count - a.count;
}

/** Options shown before "More": the rest stay one click away. */
const VISIBLE_OPTIONS = 12;

function FilterGroups({
  groups,
  state,
  onChange,
  hrefFor,
}: {
  groups: Group[];
  state: ListingState;
  onChange: (key: FilterKey, value: string | undefined) => void;
  /** The URL of the list with this filter set (or cleared): works without JS. */
  hrefFor: (key: FilterKey, value: string | undefined) => string;
}) {
  if (!groups.length)
    return <p className="text-sm text-secondary">No filters for these results.</p>;
  const chip = (g: Group) =>
    function FilterChip(o: Group['options'][number]) {
      const on = state.filters[g.key] === o.value;
      return (
        <a
          key={o.value}
          href={hrefFor(g.key, on ? undefined : o.value)}
          className="chip"
          aria-current={on ? 'true' : undefined}
          onClick={(e) => {
            e.preventDefault();
            onChange(g.key, on ? undefined : o.value);
          }}
        >
          {on && (
            <svg
              className="h-3.5 w-3.5"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="3"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden="true"
            >
              <path d="m5 12 4.5 4.5L19 7" />
            </svg>
          )}
          {o.label}
          {o.count > 0 && (
            <span className={on ? 'opacity-80' : 'text-secondary'}>{o.count.toLocaleString()}</span>
          )}
          {on && <span className="sr-only"> (selected)</span>}
        </a>
      );
    };
  return (
    <div className="flex flex-col gap-6">
      {groups.map((g) => (
        <fieldset key={g.key}>
          <legend className="text-sm font-semibold text-main">{g.label}</legend>
          <div className="mt-3 flex flex-wrap gap-2">
            {g.options.slice(0, VISIBLE_OPTIONS).map(chip(g))}
          </div>
          {g.options.length > VISIBLE_OPTIONS && (
            <details className="mt-2">
              <summary className="link cursor-pointer text-sm">
                {g.options.length - VISIBLE_OPTIONS} more
                <span className="sr-only"> {g.label.toLowerCase()} options</span>
              </summary>
              <div className="mt-3 flex flex-wrap gap-2">
                {g.options.slice(VISIBLE_OPTIONS).map(chip(g))}
              </div>
            </details>
          )}
        </fieldset>
      ))}
    </div>
  );
}

function SortSelect({
  value,
  hasQuery,
  action,
  hidden,
  onChange,
}: {
  value: ListingState['sort'];
  hasQuery: boolean;
  /** GET target and the other params, so sorting works without JavaScript. */
  action: string;
  hidden: [string, string][];
  onChange: (v: ListingState['sort']) => void;
}) {
  const id = useId();
  const options: ListingState['sort'][] = hasQuery
    ? ['relevance', 'recent', 'closing_soon']
    : ['recent', 'closing_soon'];
  return (
    <form
      method="get"
      action={action}
      className="ml-auto flex items-center gap-2"
      onSubmit={(e) => e.preventDefault()}
    >
      {hidden.map(([k, v]) => (
        <input key={k} type="hidden" name={k} value={v} />
      ))}
      <label htmlFor={id} className="text-sm text-secondary">
        Sort
      </label>
      <select
        id={id}
        name="sort"
        value={options.includes(value) ? value : options[0]}
        onChange={(e) => onChange(e.target.value as ListingState['sort'])}
        className="min-h-[40px] rounded-full border-[1.5px] border-muted bg-surface py-1.5 pl-3 pr-8 text-sm font-semibold text-main"
      >
        {options.map((o) => (
          <option key={o} value={o}>
            {SORT_LABELS[o]}
          </option>
        ))}
      </select>
      <noscript>
        <button type="submit" className="btn-secondary btn-sm">
          Apply
        </button>
      </noscript>
    </form>
  );
}

export function SearchBar({
  q,
  l,
  label,
  action,
  hidden = [],
  onSubmit,
}: {
  q: string;
  l: string;
  label: string;
  /** GET target and the params to keep (filters, a chosen sort) without JavaScript. */
  action?: string;
  hidden?: [string, string][];
  onSubmit: (q: string, l: string) => void;
}) {
  const [what, setWhat] = useState(q);
  const [where, setWhere] = useState(l);
  const whatId = useId();
  const whereId = useId();
  const submit = (e: FormEvent) => {
    e.preventDefault();
    onSubmit(what.trim(), where.trim());
  };
  return (
    <form
      role="search"
      aria-label={`Search ${label}`}
      method="get"
      action={action}
      onSubmit={submit}
      className="search-bar"
    >
      {hidden.map(([k, v]) => (
        <input key={k} type="hidden" name={k} value={v} />
      ))}
      <div className="search-field">
        <label htmlFor={whatId}>What</label>
        <input
          id={whatId}
          type="search"
          name="q"
          value={what}
          onChange={(e) => setWhat(e.target.value)}
          placeholder="Job title, skill or company"
          enterKeyHint="search"
          autoComplete="off"
        />
      </div>
      <div className="search-field">
        <label htmlFor={whereId}>Where</label>
        <input
          id={whereId}
          type="text"
          name="l"
          value={where}
          onChange={(e) => setWhere(e.target.value)}
          placeholder="Town or region"
          autoComplete="address-level2"
        />
      </div>
      <button type="submit" className="btn-primary search-submit">
        Search
      </button>
    </form>
  );
}

function NoResults({
  meta,
  state,
  fixed,
  onAllCountries,
  onClear,
}: {
  meta: KindMeta;
  state: ListingState;
  fixed: Partial<Record<FilterKey, string>>;
  onAllCountries: () => void;
  onClear: () => void;
}) {
  const hasQueryOrFilters = !!state.q || !!state.l || activeFilterCount(state, fixed) > 0;
  const canWiden = !!state.filters.country && fixed.country === undefined;
  return (
    // A long unbroken query must wrap, not push the page sideways.
    <div data-testid="search-no-results" className="[overflow-wrap:anywhere]">
      <EmptyState
        title={state.q ? `Nothing matches “${state.q}” yet` : meta.empty}
        action={
          <>
            {canWiden && (
              <button type="button" className="btn-primary" onClick={onAllCountries}>
                Search all countries
              </button>
            )}
            {hasQueryOrFilters && (
              <button
                type="button"
                className={canWiden ? 'btn-secondary' : 'btn-primary'}
                onClick={onClear}
              >
                Clear search and filters
              </button>
            )}
            <a href={`/${meta.path === 'jobs' ? 'jobs' : meta.path}/`} className="btn-ghost">
              Browse all {meta.label.toLowerCase()}
            </a>
          </>
        }
      >
        {state.q
          ? 'Try a shorter or more general word, check the spelling, or widen the filters.'
          : 'New listings arrive every morning. Create a free profile and we will tell you when one fits.'}
      </EmptyState>
    </div>
  );
}

/** What a list island renders from: its mount's data-* and the page URL (browser or server). */
export function listingConfig(env: IslandEnv): {
  kind: string;
  fixed: Partial<Record<FilterKey, string>>;
  search: string;
  titled: boolean;
} {
  const d = env.dataset;
  const params = new URLSearchParams(env.search);
  const queryKind = d.kindFromQuery ? params.get('kind')?.toLowerCase() : undefined;
  const kind = (queryKind && KINDS.some((k) => k.kind === queryKind) ? queryKind : d.kind) || 'job';
  const fixed: Partial<Record<FilterKey, string>> = {};
  if (d.country) fixed.country = d.country.toUpperCase();
  if (d.category) fixed.category = d.category;
  // /categories/<slug>/ shell: the category comes from the path.
  if (d.categoryFromPath) {
    const slug = categorySlugFromPath(env.pathname);
    if (slug) fixed.category = slug;
  }
  return { kind, fixed, search: env.search, titled: !!d.categoryFromPath || !!queryKind };
}

/**
 * Heading for a list page named after its category and type ("Education
 * scholarships"), or null when the static heading stands. The server writes
 * it into the HTML; the island applies the same on pages it did not render.
 */
export function listingHeading(env: IslandEnv): { title: string; crumb: string } | null {
  const { kind, fixed, titled } = listingConfig(env);
  if (!titled) return null;
  const meta = kindMeta(kind);
  const label = fixed.category ? categoryLabel(fixed.category) : '';
  const title = label ? `${label} ${meta.kind === 'job' ? 'jobs' : meta.label}` : meta.label;
  return { title, crumb: label };
}

/** The first-page request the island makes, for the server renderer (ssr/render.tsx). */
export function listingFirstRequest(env: IslandEnv): SearchParams {
  const c = listingConfig(env);
  return searchParamsFor(kindMeta(c.kind).kind, readState(c.search, c.fixed));
}

/** Island entry: settings come from the island environment (mount data-* and URL). */
export default function ListingIsland() {
  const env = useIsland();
  const { kind, fixed, search } = listingConfig(env);
  useEffect(() => {
    const heading = listingHeading(env);
    if (!heading) return;
    const h1 = document.querySelector('[data-listing-title]');
    if (h1) h1.textContent = heading.title;
    const crumb = document.querySelector('nav[aria-label="Breadcrumb"] [aria-current="page"]');
    if (crumb && heading.crumb) crumb.textContent = heading.crumb;
    document.title = document.title.replace(/^[^·]+/, `${heading.title} `);
  }, []);
  // Keep anything typed into the static form while the script was loading.
  const el = typeof document !== 'undefined' ? document.getElementById('mount-listing') : null;
  const typed = {
    q: el?.querySelector<HTMLInputElement>('input[name="q"]')?.value.trim() ?? '',
    l: el?.querySelector<HTMLInputElement>('input[name="l"]')?.value.trim() ?? '',
  };
  return (
    <ListingBrowser
      kind={kind}
      fixed={fixed}
      search={search}
      pathname={env.pathname}
      showSearch={env.dataset.search !== '0'}
      typed={typed}
    />
  );
}
