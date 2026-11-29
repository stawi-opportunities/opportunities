import { useEffect, useMemo, useRef, type ReactNode } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { feed, loadTierPage } from '@/api/search';
import type {
  Facets,
  FeedParams,
  FeedResponse,
  FeedTier,
  SearchResult,
  TierPageParams,
} from '@/types/search';
import { JobRow } from './JobRow';
import { buildBoost, countryLabel, getVisitorLocale } from '@/utils/locale';
import { useI18n } from '@/i18n/I18nProvider';

// Cascade is the tiered-feed view. Renders whatever sections the
// server returned in order (preferred → local → regional → global),
// with per-section "load more" driven by the tier's cursor so each
// section paginates independently.
//
// Snappiness strategy:
//   - first render returns the full cascade in one request (parallel
//     fan-out server-side)
//   - filter / search-string changes re-run the root query with the
//     React-Query cache keeping the previous data on screen so the
//     user never sees a blank list mid-edit
//   - "Load more" prefetches the next page 400px before the button
//     enters the viewport via IntersectionObserver
//   - preferences (signed-in) land as `boost_*` params on the root
//     query; CF-IPCountry / Accept-Language drive the server fallback.
export interface CascadeProps {
  /** Common filters that apply within every tier (category / seniority
   *  / employment / remote / text query). Changing these re-fetches. */
  filters?: {
    q?: string;
    category?: string;
    remote_type?: string;
    employment_type?: string;
    seniority?: string;
    sort?: FeedParams['sort'];
  };
  /** Logged-in user's declared preferences. Empty arrays → no
   *  preferred tier, cascade begins with "local". */
  preferredCountries?: string[];
  preferredLanguages?: string[];
  /** Jobs per section in the initial cascade (default 25). */
  tierLimit?: number;
  /** Callback so parent can surface the context (e.g. "Showing jobs
   *  near Kenya · [change]"). */
  onContextChange?: (country: string, languages: string[]) => void;
  /** Callback emitting facet counts once the feed response lands —
   *  lets the Search page keep filter checkbox counts without a
   *  duplicate /api/search call. */
  onFacets?: (facets: Facets) => void;
  /** Explicit override for the country used in the feed request.
   *  Set by per-country landing pages (/l/KE/) so the cascade
   *  ignores the visitor's detected locale on pages that are
   *  dedicated to a specific country. */
  overrideCountry?: string;
  /** Explicit override for the language list used in the feed
   *  request. Same rationale as overrideCountry. */
  overrideLanguages?: string[];
  /** A country the user filtered on (Search page facet / ?country=).
   *  Unlike overrideCountry it is a filter: only the tiers scoped to
   *  that country are shown, never the "rest of the world" tiers. */
  countryFilter?: string;
  /** Rendered instead of the tiers when no tier has a single job. */
  emptyState?: ReactNode;
  /** Fires once per feed response with the number of jobs rendered. */
  onResults?: (info: { jobs: number; hasMore: boolean }) => void;
}

function tierInCountry(tier: FeedTier, cc: string): boolean {
  const want = cc.toUpperCase();
  if (tier.country && tier.country.toUpperCase() === want) return true;
  return (tier.countries ?? []).some((c) => c.toUpperCase() === want);
}

/** Feed request params: shared with the server renderer (same query key). */
export function buildFeedParams(o: {
  filters: NonNullable<CascadeProps['filters']>;
  tierLimit: number;
  country: string;
  languages: string[];
  preferredCountries: string[];
  preferredLanguages: string[];
}): FeedParams {
  const p: FeedParams = {
    ...o.filters,
    // Default newest-first so cascade tiers surface fresh roles.
    sort: o.filters.sort ?? 'recent',
    tier_limit: o.tierLimit,
  };
  if (o.country) p.country = o.country;
  if (o.languages.length) p.lang = o.languages.join(',');
  const boost = buildBoost(o.preferredCountries.join(','), o.preferredLanguages.join(','));
  if (boost.countries.length) p.boost_countries = boost.countries.join(',');
  if (boost.languages.length) p.boost_languages = boost.languages.join(',');
  return p;
}

export const feedKey = (params: FeedParams) => ['feed', params, 'api'] as const;

export default function Cascade(props: CascadeProps) {
  const { t } = useI18n();
  const {
    filters = {},
    preferredCountries = [],
    preferredLanguages = [],
    tierLimit = 25,
    overrideCountry,
    overrideLanguages,
    countryFilter,
  } = props;

  // Resolve visitor locale once per render; the heavy lifting is
  // memoised inside getVisitorLocale(). Per-page overrides win so
  // /l/KE/ doesn't cascade "near the visitor" — it cascades near KE.
  const detected = useMemo(getVisitorLocale, []);
  const effectiveCountry = countryFilter || overrideCountry || detected.country;
  const effectiveLanguages = overrideLanguages ?? detected.languages;

  const feedParams = useMemo<FeedParams>(
    () =>
      buildFeedParams({
        filters,
        tierLimit,
        country: effectiveCountry,
        languages: effectiveLanguages,
        preferredCountries,
        preferredLanguages,
      }),
    [
      filters,
      tierLimit,
      effectiveCountry,
      effectiveLanguages,
      preferredCountries,
      preferredLanguages,
    ]
  );

  const q = useQuery<FeedResponse>({
    queryKey: feedKey(feedParams),
    queryFn: () => feed(feedParams),
    staleTime: 5 * 60_000,
    // Do NOT use placeholderData: previously we kept old tiers on
    // screen during a refetch, which produced a data-mixup effect
    // when a search query fired: e.g. "airbnb" jobs stayed rendered
    // while the "stripe" results loaded, making it look like both
    // were returned together. React Query's default behaviour (data
    // goes undefined on key change → skeleton → new data) is what
    // the user expects — a clear result plate before the new set.
  });

  useEffect(() => {
    if (q.data?.context && props.onContextChange) {
      props.onContextChange(q.data.context.country, q.data.context.languages);
    }
  }, [q.data?.context.country, q.data?.context.languages, props.onContextChange, q.data?.context]);

  useEffect(() => {
    if (q.data?.facets && props.onFacets) {
      props.onFacets(q.data.facets);
    }
  }, [q.data?.facets, props.onFacets]);

  // Empty tiers render as a bare heading over an empty box; drop them. With a
  // country filter only that country's tiers count as results.
  const tiers = useMemo(() => {
    const all = q.data?.tiers ?? [];
    return all.filter(
      (tier) => tier.jobs.length > 0 && (!countryFilter || tierInCountry(tier, countryFilter))
    );
  }, [q.data?.tiers, countryFilter]);

  const onResults = props.onResults;
  useEffect(() => {
    if (!q.data || !onResults) return;
    onResults({
      jobs: tiers.reduce((n, tier) => n + tier.jobs.length, 0),
      hasMore: tiers.some((tier) => tier.has_more),
    });
  }, [q.data, tiers, onResults]);

  if (q.isLoading && !q.data) return <CascadeSkeleton />;
  if (q.data && tiers.length === 0)
    return (
      <>
        {props.emptyState ?? (
          <p className="mt-8 text-center text-sm text-secondary">{t('search.noResults')}</p>
        )}
      </>
    );
  if (q.isError || !q.data) {
    return (
      <div className="mt-8 text-center">
        <p className="mb-3 text-sm text-secondary">{t('error.feedLoad')}</p>
        <button type="button" onClick={() => q.refetch()} className="btn-primary min-h-[44px] px-4">
          {t('cta.retry')}
        </button>
      </div>
    );
  }

  return (
    <div className="mt-2 space-y-10">
      {tiers.map((tier) => (
        <TierSection
          key={tier.id}
          tier={tier}
          filters={filters}
          effectiveCountry={effectiveCountry}
        />
      ))}
    </div>
  );
}

function TierSection({
  tier,
  filters,
  effectiveCountry,
}: {
  tier: FeedTier;
  filters: NonNullable<CascadeProps['filters']>;
  effectiveCountry: string;
}) {
  const pageParams = useMemo<TierPageParams>(() => {
    return {
      q: filters.q,
      category: filters.category,
      remote_type: filters.remote_type,
      employment_type: filters.employment_type,
      seniority: filters.seniority,
      sort: filters.sort ?? 'recent',
      country: tier.country ?? '',
      countries: tier.countries?.join(',') ?? '',
      language: tier.language ?? '',
      limit: 25,
    };
  }, [tier, filters]);

  const infinite = useInfiniteQuery({
    queryKey: ['feed-tier', tier.id, pageParams, tier.cursor],
    enabled: false, // fetchNextPage() kicks this off; initial data seeded from parent.
    initialPageParam: '' as string,
    // `getNextPageParam` returns the cursor to fetch *next*, or
    // undefined to mean "no more". Pagination model: cursor points at
    // the posted_at/id pair of the last item in the previous page.
    // Guard against the backend emitting has_more=true with an empty
    // cursor (historic bug when the tail row had NULL posted_at) —
    // an empty cursor refetches page 1 and loops forever. Treat it
    // the same as has_more=false on the client side too.
    getNextPageParam: (last: { cursor_next: string; has_more: boolean }) =>
      last.has_more && last.cursor_next ? last.cursor_next : undefined,
    queryFn: ({ pageParam }) => loadTierPage({ ...pageParams, cursor: pageParam || undefined }),
    initialData: {
      pages: [{ jobs: tier.jobs, cursor_next: tier.cursor, has_more: tier.has_more }],
      pageParams: [''],
    },
  });

  // All jobs fetched for this tier, flattened from the pages.
  const allJobs: SearchResult[] = useMemo(() => {
    const pages = infinite.data?.pages ?? [];
    const seen = new Set<string>();
    const out: SearchResult[] = [];
    for (const page of pages) {
      for (const j of page.jobs) {
        // Defensive: the server de-dupes across tiers via
        // ExcludeCountries, but an unlucky overlap in cursors could
        // duplicate inside one tier if a job's posted_at ticks. Keep
        // a tiny set as guard.
        if (!seen.has(j.id)) {
          seen.add(j.id);
          out.push(j);
        }
      }
    }
    return out;
  }, [infinite.data]);

  const lastPage = infinite.data?.pages?.[infinite.data.pages.length - 1];
  // Both conditions required: server says has_more AND we have a cursor
  // to advance with. Without the cursor the sentinel would render a
  // forever-spinning "Loading more…" row because getNextPageParam
  // returns undefined and fetchNextPage is a no-op.
  const hasMore = !!(lastPage?.has_more && lastPage.cursor_next);

  return (
    <section aria-labelledby={`tier-${tier.id}`} className="min-w-0">
      <header className="flex items-baseline justify-between border-b border-muted pb-2">
        <h2 id={`tier-${tier.id}`} className="text-lg font-semibold text-main">
          {tier.label}
        </h2>
        <TierScopeNote tier={tier} effectiveCountry={effectiveCountry} />
      </header>

      <ul className="mt-3 divide-y divide-muted rounded-lg border border-muted">
        {allJobs.map((j) => (
          <JobRow key={`${tier.id}-${j.id}`} result={j} />
        ))}
      </ul>

      {hasMore && (
        <InfiniteSentinel
          onVisible={() => infinite.fetchNextPage()}
          busy={infinite.isFetchingNextPage}
        />
      )}
    </section>
  );
}

function TierScopeNote({ tier, effectiveCountry }: { tier: FeedTier; effectiveCountry: string }) {
  const { t } = useI18n();
  const parts: string[] = [];
  if (tier.id === 'preferred') parts.push(t('cascade.yourPreferences'));
  if (tier.country) parts.push(countryLabel(tier.country));
  if (tier.language) parts.push(tier.language.toUpperCase());
  if (!parts.length && tier.id === 'global') {
    parts.push(
      effectiveCountry
        ? t('cascade.outside').replace('{country}', countryLabel(effectiveCountry))
        : t('cascade.worldwide')
    );
  }
  if (!parts.length) return null;
  return (
    <span className="text-xs uppercase tracking-wide text-secondary">{parts.join(' · ')}</span>
  );
}

// Invisible sentinel + small loading row. Stable IntersectionObserver
// created once at mount; it reads the latest `onVisible` and `busy`
// via refs so parent re-renders don't tear it down.
//
// Previous implementation re-created the observer on every parent
// render (handleIntersect was a new callback each time because
// onVisible was an inline arrow function from the caller). Each
// re-observation fires an immediate callback for the current
// intersection state, and when that landed right after a fetch
// completed it would re-fire fetchNextPage — an infinite-loop
// scroll. The stable-ref pattern below fires exactly once per
// intersect transition, and React Query's fetchNextPage is itself a
// no-op while already in-flight, so concurrent firings are safe.
function InfiniteSentinel({ onVisible, busy }: { onVisible: () => void; busy: boolean }) {
  const ref = useRef<HTMLDivElement | null>(null);
  // Keep latest callback + busy-flag in a ref so the observer
  // callback always sees fresh values without re-observation.
  const latest = useRef({ onVisible, busy });
  latest.current.onVisible = onVisible;
  latest.current.busy = busy;

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const obs = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          if (e.isIntersecting && !latest.current.busy) {
            latest.current.onVisible();
          }
        }
      },
      { rootMargin: '600px 0px' }
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, []); // mount-only; observer survives every parent re-render

  return (
    <div ref={ref} className="mt-4 flex items-center justify-center py-4" aria-hidden={!busy}>
      {busy ? (
        <div
          className="flex items-center gap-2 text-sm text-secondary"
          role="status"
          aria-live="polite"
        >
          <span className="h-4 w-4 animate-spin rounded-full border-2 border-muted-strong border-t-accent-500" />
          <LoadingMoreLabel />
        </div>
      ) : (
        // Sentinel retains height so the observer fires reliably even
        // when the results fit exactly inside the viewport.
        <span className="h-4 w-4" />
      )}
    </div>
  );
}

function LoadingMoreLabel() {
  const { t } = useI18n();
  return <span>{t('cascade.loadingMore')}</span>;
}

function CascadeSkeleton() {
  // Shows structure (3 sections) while the first /api/feed fetch is
  // in flight — less jarring than a single tall spinner because the
  // real content lands into the same shapes.
  return (
    <div className="mt-2 space-y-10">
      {[0, 1, 2].map((i) => (
        <section key={i}>
          <div className="h-5 w-40 rounded bg-surface-muted" />
          <ul className="mt-3 space-y-px rounded-lg border border-muted">
            {Array.from({ length: 5 }).map((_, k) => (
              <li key={k} className="h-20 animate-pulse bg-surface-muted" />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

// Re-export for pages that want to render just the cascade in a page
// layout without prop drilling.
export { TierSection as CascadeSection };
