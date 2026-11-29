import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { searchJobs } from '@/api/search';
import type { SearchParams } from '@/types/search';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { JobRow } from '@/components/JobRow';
import { SortPicker } from '@/components/ui/SortPicker';
import { Spinner } from '@/components/ui/Spinner';
import { kindRoute, type ListingKind } from '@/utils/opportunityHref';
import { useIsland } from '@/ssr/island';
import {
  FIRST_PAGE,
  currentCursor,
  nextPage,
  pageNumber,
  prevPage,
  trailFromSearch,
  writeTrail,
  type CursorTrail,
} from '@/utils/cursorTrail';

const PAGE_SIZE = 25;

type FilterChip = {
  label: string;
  key: 'remote_type' | 'employment_type' | 'seniority';
  value: string;
};

const CHIPS: FilterChip[] = [
  { label: 'Remote', key: 'remote_type', value: 'remote' },
  { label: 'Full-time', key: 'employment_type', value: 'full_time' },
  { label: 'Part-time', key: 'employment_type', value: 'part_time' },
  { label: 'Contract', key: 'employment_type', value: 'contract' },
  { label: 'Entry', key: 'seniority', value: 'entry' },
  { label: 'Senior', key: 'seniority', value: 'senior' },
];

function writeTrailToURL(t: CursorTrail, mode: 'push' | 'replace' = 'push'): void {
  if (typeof window === 'undefined') return;
  const url = writeTrail(new URL(window.location.href), t);
  const next = url.pathname + url.search + url.hash;
  if (mode === 'replace') window.history.replaceState({}, '', next);
  else window.history.pushState({}, '', next); // Back/Forward moves between pages
}

export const LIST_PAGE_SIZE = PAGE_SIZE;

/**
 * Search params for one list page: shared by the island and the Pages
 * Function that server-renders the first page, so both use the same query
 * key (the server seeds it, the client renders from it without refetching).
 */
export function listSearchParams(
  kind: ListingKind,
  cursor: string,
  sort: SearchParams['sort'] = 'recent',
  active: Partial<Record<FilterChip['key'], string>> = {}
): SearchParams {
  return {
    kind,
    sort,
    limit: PAGE_SIZE,
    ...(cursor ? { cursor } : {}),
    ...active,
  };
}

/**
 * List page for one listing type (/jobs/, /scholarships/, /tenders/, /deals/,
 * /funding/). Same template for every type; the job-only chips (remote,
 * employment, level) only show on /jobs/.
 */
export default function JobList() {
  const island = useIsland();
  // Listing type comes from the mount's data-kind (jobs by default).
  const [kind] = useState<ListingKind>(() => kindRoute(island.dataset.kind).kind);
  const route = kindRoute(kind);
  const noun = route.plural.toLowerCase();
  const chips = kind === 'job' ? CHIPS : [];
  const [active, setActive] = useState<Partial<Record<FilterChip['key'], string>>>({});
  const [sort, setSort] = useState<SearchParams['sort']>('recent');
  // Opaque keyset cursors from the API (never offsets): Previous/Next paging.
  const [trail, setTrail] = useState<CursorTrail>(() => trailFromSearch(island.search));
  const page = pageNumber(trail);
  const listTopRef = useRef<HTMLDivElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);

  // Keep page state in sync with browser Back/Forward.
  useEffect(() => {
    function onPopState() {
      setTrail(trailFromSearch(window.location.search));
    }
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  const goTo = useCallback((next: CursorTrail, opts?: { replace?: boolean; scroll?: boolean }) => {
    setTrail(next);
    writeTrailToURL(next, opts?.replace ? 'replace' : 'push');
    if (opts?.scroll !== false) {
      // Prefer the list top so pagination doesn't leave the user mid-page.
      const el = listTopRef.current ?? headingRef.current;
      if (el) {
        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
      } else {
        window.scrollTo({ top: 0, behavior: 'smooth' });
      }
      // Move focus to the heading for keyboard/screen-reader continuity.
      requestAnimationFrame(() => {
        headingRef.current?.focus({ preventScroll: true });
      });
    }
  }, []);

  /** Filters/sort change the result set — always land on page 1 without stacking history. */
  function resetToFirstPage() {
    if (page === 1) return;
    goTo(FIRST_PAGE, { replace: true, scroll: true });
  }

  function toggle(chip: FilterChip) {
    setActive((prev) => {
      const current = prev[chip.key];
      if (current === chip.value) {
        const next = { ...prev };
        delete next[chip.key];
        return next;
      }
      return { ...prev, [chip.key]: chip.value };
    });
    resetToFirstPage();
  }

  function clearFilters() {
    setActive({});
    resetToFirstPage();
  }

  function onSortChange(v: SearchParams['sort']) {
    setSort(v);
    resetToFirstPage();
  }

  const cursor = currentCursor(trail);
  const searchParams = useMemo<SearchParams>(
    () => listSearchParams(kind, cursor, sort, active),
    [kind, sort, active, cursor]
  );

  const q = useQuery({
    queryKey: QUERY_KEYS.SEARCH(searchParams as Record<string, unknown>),
    queryFn: () => searchJobs(searchParams),
    staleTime: 30_000,
    placeholderData: (prev) => prev,
  });

  const total = q.data?.total ?? 0;
  const results = q.data?.results ?? [];
  // The API echoes the page size it actually used (it may cap the request).
  const pageSize = q.data?.limit || PAGE_SIZE;
  const totalPages = Math.max(1, Math.ceil(total / pageSize));
  const hasFilters = Object.keys(active).length > 0;

  const nextCursor = q.data?.cursor_next ?? '';
  const hasNext = !!(q.data?.has_more && nextCursor);
  const pager =
    page > 1 || hasNext ? (
      <CursorPager
        page={page}
        totalPages={totalPages}
        onPrev={page > 1 ? () => goTo(prevPage(trail)) : undefined}
        onNext={hasNext ? () => goTo(nextPage(trail, nextCursor)) : undefined}
        busy={q.isFetching}
      />
    ) : null;

  // A stale deep link (cursor no longer valid / past the end): back to page 1.
  useEffect(() => {
    if (q.isError && cursor) goTo(FIRST_PAGE, { replace: true, scroll: false });
  }, [q.isError, cursor, goTo]);

  const isInitialLoad = q.isLoading && !q.data;
  const isPageTransition = q.isFetching && !!q.data;

  return (
    <div className="mx-auto max-w-7xl px-4 py-8 sm:px-6 lg:px-8">
      <div className="flex flex-col gap-6 lg:flex-row lg:items-start lg:gap-10">
        <div className="min-w-0 flex-1">
          <div className="flex items-center justify-between gap-4">
            <h1
              ref={headingRef}
              tabIndex={-1}
              className="text-3xl font-bold text-main outline-none"
            >
              All {noun}
            </h1>
            <a href="/onboarding/" className="btn-primary hidden sm:inline-flex">
              Create profile
            </a>
          </div>

          <div className="mt-5 flex flex-wrap items-center gap-2">
            {chips.map((chip) => {
              const on = active[chip.key] === chip.value;
              return (
                <button
                  key={`${chip.key}-${chip.value}`}
                  type="button"
                  onClick={() => toggle(chip)}
                  aria-pressed={on}
                  className={[
                    'inline-flex items-center rounded-full border px-4 py-1.5 text-sm font-medium transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-accent-500',
                    on
                      ? 'border-accent-500 bg-accent-500/10 text-accent-700 dark:text-accent-300'
                      : 'border-muted-strong bg-surface text-secondary hover:border-accent-500/50 hover:text-main',
                  ].join(' ')}
                >
                  {chip.label}
                </button>
              );
            })}
            {hasFilters && (
              <button
                type="button"
                onClick={clearFilters}
                className="ml-1 text-sm text-secondary underline hover:text-main"
              >
                Clear
              </button>
            )}
          </div>

          <div ref={listTopRef} className="mt-6">
            {/* Status line: total + page, plus subtle fetching indicator */}
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <p className="text-sm text-secondary" aria-live="polite">
                {isInitialLoad ? (
                  `Loading ${noun}…`
                ) : q.isError ? null : total === 0 ? (
                  `No ${noun} match these filters`
                ) : (
                  <>
                    <span className="font-medium text-main">{total.toLocaleString()}</span>
                    {` ${noun}`}
                    {totalPages > 1 && (
                      <>
                        {' · Page '}
                        <span className="font-medium text-main">{page}</span>
                        {' of '}
                        <span className="font-medium text-main">{totalPages}</span>
                      </>
                    )}
                  </>
                )}
              </p>
              {isPageTransition && (
                <span className="inline-flex items-center gap-1.5 text-xs text-secondary">
                  <Spinner size={14} />
                  Updating…
                </span>
              )}
            </div>

            {!isInitialLoad && !q.isError && pager && (
              <div className="mb-4 border-b border-muted pb-4">{pager}</div>
            )}

            {isInitialLoad && <SkeletonList />}

            {q.isError && (
              <div
                className="mt-4 rounded-md bg-accent-500/10 p-4 text-sm text-red-500"
                role="alert"
              >
                Could not load {noun}.{' '}
                <button
                  type="button"
                  onClick={() => void q.refetch()}
                  className="font-medium underline hover:text-red-400"
                >
                  Retry
                </button>
              </div>
            )}

            {q.data && !isInitialLoad && (
              <>
                {results.length === 0 ? (
                  <div className="rounded-lg border border-muted bg-surface px-4 py-12 text-center">
                    <p className="text-sm font-medium text-main">No {noun} found</p>
                    <p className="mt-1 text-sm text-secondary">
                      Try clearing filters or using advanced search.
                    </p>
                    {hasFilters && (
                      <button
                        type="button"
                        onClick={clearFilters}
                        className="btn-primary mt-4 inline-flex"
                      >
                        Clear filters
                      </button>
                    )}
                  </div>
                ) : (
                  <ul
                    className={[
                      'overflow-hidden rounded-lg border border-muted bg-surface',
                      isPageTransition ? 'opacity-70 transition-opacity' : '',
                    ].join(' ')}
                    aria-busy={isPageTransition || undefined}
                  >
                    {results.map((r) => (
                      <JobRow key={r.id} result={r} />
                    ))}
                  </ul>
                )}

                {results.length > 0 && pager && <div className="mt-4">{pager}</div>}
              </>
            )}
          </div>
        </div>

        <aside className="hidden w-64 shrink-0 lg:block">
          <div className="rounded-xl border border-muted bg-surface p-5 shadow-sm">
            <h3 className="text-sm font-semibold text-main">Filters</h3>
            <div className="mt-4">
              <SortPicker value={sort} onChange={onSortChange} />
            </div>
            <div className="mt-4 space-y-4">
              {(kind === 'job'
                ? (['remote_type', 'employment_type', 'seniority'] as const)
                : []
              ).map((key) => (
                <div key={key}>
                  <label className="block text-xs font-medium uppercase tracking-wide text-secondary">
                    {key === 'remote_type'
                      ? 'Remote'
                      : key === 'employment_type'
                        ? 'Employment'
                        : 'Level'}
                  </label>
                  <div className="mt-2 flex flex-wrap gap-2">
                    {CHIPS.filter((c) => c.key === key).map((c) => {
                      const on = active[c.key] === c.value;
                      return (
                        <button
                          key={c.value}
                          type="button"
                          onClick={() => toggle(c)}
                          aria-pressed={on}
                          className={`rounded-full border px-3 py-1 text-xs font-medium transition-colors ${
                            on
                              ? 'border-accent-500 bg-accent-500/10 text-accent-700 dark:text-accent-300'
                              : 'border-muted bg-surface-muted text-secondary hover:border-accent-500/50'
                          }`}
                        >
                          {c.label}
                        </button>
                      );
                    })}
                  </div>
                </div>
              ))}
              {hasFilters && (
                <button
                  type="button"
                  onClick={clearFilters}
                  className="min-h-[44px] w-full rounded-md border border-muted py-1.5 text-xs font-medium text-secondary transition-colors hover:border-muted-strong hover:text-main"
                >
                  Clear all filters
                </button>
              )}
            </div>
          </div>
          <div className="mt-4 rounded-xl border border-muted bg-surface p-5 shadow-sm">
            <h3 className="text-sm font-semibold text-main">Looking for more?</h3>
            <p className="mt-1 text-xs text-secondary">
              Use full search for keyword, location, and salary filters.
            </p>
            <a href="/search/" className="btn-primary mt-3 inline-flex w-full px-4 py-2 text-xs">
              Advanced search →
            </a>
          </div>
        </aside>
      </div>
    </div>
  );
}

function SkeletonList() {
  return (
    <ul
      className="overflow-hidden rounded-lg border border-muted bg-surface"
      aria-hidden="true"
      aria-busy="true"
    >
      {Array.from({ length: 8 }, (_, i) => (
        <li key={i} className="border-b border-muted px-4 py-4 last:border-b-0 sm:px-6">
          <div className="flex items-start gap-4 animate-pulse">
            <div className="h-10 w-10 shrink-0 rounded bg-surface-muted" />
            <div className="min-w-0 flex-1 space-y-2">
              <div className="h-4 w-2/3 max-w-xs rounded bg-surface-muted" />
              <div className="h-3 w-1/2 max-w-[12rem] rounded bg-surface-muted" />
              <div className="h-3 w-1/3 max-w-[8rem] rounded bg-surface-muted" />
            </div>
            <div className="h-3 w-12 shrink-0 rounded bg-surface-muted" />
          </div>
        </li>
      ))}
    </ul>
  );
}

function CursorPager({
  page,
  totalPages,
  onPrev,
  onNext,
  busy,
}: {
  page: number;
  totalPages: number;
  onPrev?: () => void;
  onNext?: () => void;
  busy: boolean;
}) {
  return (
    <nav aria-label="Pagination" className="flex items-center justify-between gap-3">
      <button
        type="button"
        onClick={onPrev}
        disabled={!onPrev || busy}
        className="btn-secondary min-h-[44px] px-4 disabled:opacity-50"
      >
        ← Previous
      </button>
      <span className="text-sm text-secondary" aria-current="page">
        Page {page}
        {totalPages > 1 ? ` of ${totalPages}` : ''}
      </span>
      <button
        type="button"
        onClick={onNext}
        disabled={!onNext || busy}
        className="btn-secondary min-h-[44px] px-4 disabled:opacity-50"
      >
        Next →
      </button>
    </nav>
  );
}
