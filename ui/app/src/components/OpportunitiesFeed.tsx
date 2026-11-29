import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  dismissMatch,
  fetchOpportunities,
  starOpportunity,
  unstarOpportunity,
  type FeedItem,
  type OpportunityFilter,
} from '@/api/candidates';
import { fetchSnapshot } from '@/api/snapshot';
import type { OpportunitySnapshot as ApiSnapshot } from '@/types/snapshot';
import { OpportunityCard, type OpportunitySnapshot } from './OpportunityCard';
import { EmptyFeedState } from '@/components/dashboard/EmptyFeedState';
import {
  FilterChips,
  readFiltersFromURL,
  type FeedFilters,
} from '@/components/dashboard/FilterChips';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';
import { useToast } from '@/hooks/useToast';
import { useSubscription } from '@/hooks/useSubscription';
import { matchAllowance, splitShortlist } from '@/utils/freeTier';
import { LockedMatches } from '@/components/dashboard/LockedMatches';
import { SortPicker } from '@/components/ui/SortPicker';
import type { SearchParams } from '@/types/search';
import { openApplyAndTrack } from '@/utils/apply';
import {
  compareScoreDesc,
  DEFAULT_MIN_FIT_PERCENT,
  minFitPercentToScore,
  scoreToPercent,
} from '@/utils/matchScore';

const FILTER_KEYS: { id: OpportunityFilter; labelKey: StringKey }[] = [
  { id: 'all', labelKey: 'feed.all' },
  { id: 'matches', labelKey: 'feed.matches' },
  { id: 'starred', labelKey: 'feed.starred' },
  { id: 'applied', labelKey: 'feed.applied' },
];

function readFilterFromURL(): OpportunityFilter {
  if (typeof window === 'undefined') return 'all';
  const v = new URL(window.location.href).searchParams.get('filter');
  if (v === 'matches' || v === 'starred' || v === 'applied') return v;
  return 'all';
}

function writeFilterToURL(filter: OpportunityFilter) {
  if (typeof window === 'undefined') return;
  const url = new URL(window.location.href);
  if (filter === 'all') url.searchParams.delete('filter');
  else url.searchParams.set('filter', filter);
  window.history.pushState({}, '', url.toString());
}

function locationFromParts(
  city?: string,
  region?: string,
  country?: string,
  remote?: boolean
): string | undefined {
  const parts = [city, region, country].filter(Boolean);
  if (remote && !parts.some((p) => /remote/i.test(String(p)))) {
    parts.push('Remote');
  }
  return parts.length ? parts.join(', ') : remote ? 'Remote' : undefined;
}

function toCardSnapshot(snap: ApiSnapshot | null): OpportunitySnapshot | null {
  if (!snap) return null;
  return {
    title: snap.title,
    company: snap.issuing_entity,
    location: snap.anchor_location
      ? [snap.anchor_location.city, snap.anchor_location.region, snap.anchor_location.country]
          .filter(Boolean)
          .join(', ')
      : snap.remote
        ? 'Remote'
        : undefined,
    posted_at: snap.posted_at,
    deadline: snap.deadline,
    salary_min: snap.amount_min,
    salary_max: snap.amount_max,
    currency: snap.currency,
    kind: snap.kind,
    id: snap.id,
    slug: snap.slug,
    has_how_to_apply: snap.has_how_to_apply,
    apply_url: snap.apply_url,
  };
}

/** Prefer feed-join enrichment so cards never depend on public slug-only lookup. */
function feedItemToSnapshot(it: FeedItem): OpportunitySnapshot | null {
  if (!it.title && !it.slug) return null;
  return {
    title: it.title || it.opportunity_id,
    company: it.company,
    location: locationFromParts(it.city, it.region, it.country, it.remote),
    posted_at: it.posted_at,
    deadline: it.deadline,
    salary_min: it.salary_min,
    salary_max: it.salary_max,
    currency: it.currency,
    kind: it.kind,
    id: it.opportunity_id,
    slug: it.slug,
    has_how_to_apply: it.has_how_to_apply,
    apply_url: it.apply_url,
  };
}

export function OpportunitiesFeed({
  initialFilter,
  preferScoreSort = false,
  hideFilterChips = false,
  pageSize = 20,
  minFitPercent = DEFAULT_MIN_FIT_PERCENT,
}: {
  /** When set (e.g. matches section), prefer this over the URL on first paint. */
  initialFilter?: OpportunityFilter;
  /** Sort by match score descending (matches view). Server already ranks score DESC. */
  preferScoreSort?: boolean;
  /** Hide all/matches/starred/applied chips when parent owns mode. Also hides kind/remote chips. */
  hideFilterChips?: boolean;
  /** Page size for cursor pagination (matches shortlist defaults smaller). */
  pageSize?: number;
  /** Minimum match fit % for the matches shortlist (70–95). */
  minFitPercent?: number;
} = {}) {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const subscription = useSubscription();
  const allowance = matchAllowance(subscription.data?.status);
  const [filter, setFilter] = useState<OpportunityFilter>(
    () => initialFilter ?? readFilterFromURL()
  );
  const [feedFilters, setFeedFilters] = useState<FeedFilters>(readFiltersFromURL);
  const [sort, setSort] = useState<SearchParams['sort']>('recent');
  const [items, setItems] = useState<FeedItem[]>([]);
  const [nextCursor, setNextCursor] = useState<string | undefined>(undefined);
  const [loading, setLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [pendingItems, setPendingItems] = useState<Set<string>>(new Set());
  const [snapshots, setSnapshots] = useState<Record<string, OpportunitySnapshot | null>>({});

  const isMatchesView = filter === 'matches' || preferScoreSort;
  const minScore = minFitPercentToScore(minFitPercent);

  const counts = useMemo(
    () => ({
      all: items.length,
      matches: items.filter((i) => (i.score ?? 0) > 0).length,
      starred: items.filter((i) => i.starred).length,
      applied: items.filter((i) => i.application).length,
    }),
    [items]
  );

  const filteredItems = useMemo(() => {
    let result = items;
    // Client-side tighten: hide rows below the slider even if already loaded.
    if (isMatchesView && minFitPercent > DEFAULT_MIN_FIT_PERCENT) {
      result = result.filter((it) => {
        const pct = scoreToPercent(it.score);
        return pct != null && pct >= minFitPercent;
      });
    }
    // Kind/remote chips only on mixed feeds (jobs-only matches view skips them).
    if (!hideFilterChips) {
      if (feedFilters.remote === true) {
        result = result.filter((it) => {
          if (it.remote) return true;
          const snap = snapshots[it.opportunity_id];
          return snap?.location?.toLowerCase().includes('remote') ?? false;
        });
      } else if (feedFilters.remote === false) {
        result = result.filter((it) => {
          if (it.remote) return false;
          const snap = snapshots[it.opportunity_id];
          return snap ? !snap.location?.toLowerCase().includes('remote') : true;
        });
      }
      if (feedFilters.kind) {
        result = result.filter((it) => {
          if (it.kind) return it.kind === feedFilters.kind;
          const snap = snapshots[it.opportunity_id];
          return snap?.kind === feedFilters.kind;
        });
      }
    }
    if (preferScoreSort) {
      result = [...result].sort((a, b) => compareScoreDesc(a.score, b.score));
    }
    return result;
  }, [
    items,
    snapshots,
    feedFilters,
    preferScoreSort,
    hideFilterChips,
    isMatchesView,
    minFitPercent,
  ]);

  // Free tier: unpaid users see the first few matches; the rest are locked.
  const shortlist = useMemo(
    () => splitShortlist(filteredItems, allowance),
    [filteredItems, allowance]
  );

  const load = useCallback(
    async (f: OpportunityFilter, cursor?: string) => {
      setLoading(true);
      setHasError(false);
      try {
        // Matches: server ranks by fit score DESC (rerank-aware). Other filters
        // may pass recency-oriented sort for UI only (API ranks score-first still).
        const page = await fetchOpportunities({
          filter: f,
          cursor,
          limit: pageSize,
          sort: preferScoreSort || f === 'matches' ? 'score' : sort,
          minScore: f === 'matches' || preferScoreSort ? minScore : undefined,
        });
        setItems((prev) => (cursor ? [...prev, ...page.items] : page.items));
        setNextCursor(page.next_cursor);
        // Seed cards from feed join immediately — no public API hop required.
        const map: Record<string, OpportunitySnapshot | null> = {};
        for (const it of page.items) {
          map[it.opportunity_id] = feedItemToSnapshot(it);
        }
        setSnapshots((prev) => (cursor ? { ...prev, ...map } : map));
      } catch {
        setHasError(true);
      } finally {
        setLoading(false);
      }
    },
    [sort, pageSize, preferScoreSort, minScore]
  );

  useEffect(() => {
    void load(filter);
  }, [filter, sort, load, preferScoreSort, pageSize, minScore]);

  // Optional enrichment: when feed lacked title/slug, resolve by id (API accepts slug or canonical_id).
  useEffect(() => {
    const need = items.filter(
      (it) =>
        !it.title && (!(it.opportunity_id in snapshots) || snapshots[it.opportunity_id] === null)
    );
    if (need.length === 0) return;
    let cancelled = false;
    (async () => {
      const results = await Promise.allSettled(
        need.map((it) => fetchSnapshot(it.slug || it.opportunity_id))
      );
      if (cancelled) return;
      const map: Record<string, OpportunitySnapshot | null> = {};
      need.forEach((it, i) => {
        const r = results[i] as PromiseFulfilledResult<ApiSnapshot | null> | PromiseRejectedResult;
        const snap = r.status === 'fulfilled' ? r.value : null;
        map[it.opportunity_id] = toCardSnapshot(snap);
      });
      setSnapshots((prev) => ({ ...prev, ...map }));
    })();
    return () => {
      cancelled = true;
    };
  }, [items, snapshots]);

  const onSelectFilter = (id: OpportunityFilter) => {
    if (id === filter) return;
    writeFilterToURL(id);
    setFilter(id);
  };

  const onStar = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const snapshot = items;
      setItems((prev) =>
        prev.map((it) => (it.opportunity_id === id ? { ...it, starred: true } : it))
      );
      try {
        await starOpportunity(id);
      } catch {
        setItems(snapshot);
        toast('Failed to save.', 'error');
      } finally {
        setPendingItems((prev) => {
          const next = new Set(prev);
          next.delete(id);
          return next;
        });
      }
    },
    [items, toast]
  );

  const onUnstar = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const snapshot = items;
      setItems((prev) =>
        prev.map((it) => (it.opportunity_id === id ? { ...it, starred: false } : it))
      );
      try {
        await unstarOpportunity(id);
      } catch {
        setItems(snapshot);
        toast('Failed to remove.', 'error');
      } finally {
        setPendingItems((prev) => {
          const next = new Set(prev);
          next.delete(id);
          return next;
        });
      }
    },
    [items, toast]
  );

  const onApply = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const row = items.find((it) => it.opportunity_id === id);
      const snapshot = items;
      const now = new Date().toISOString();
      await openApplyAndTrack(id, row?.apply_url, {
        toast: (msg, kind) => toast(msg, kind),
        onTracked: () => {
          setItems((prev) =>
            prev.map((it) =>
              it.opportunity_id === id
                ? {
                    ...it,
                    application: {
                      status: 'applied',
                      applied_at: now,
                      last_event_at: now,
                      method: 'manual',
                    },
                  }
                : it
            )
          );
        },
        onTrackFailed: () => setItems(snapshot),
      });
      setPendingItems((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
    [items, toast]
  );

  const onDismiss = useCallback(
    async (matchId: string, opportunityId: string) => {
      setPendingItems((prev) => new Set(prev).add(opportunityId));
      const snapshot = items;
      // Optimistic remove
      setItems((prev) => prev.filter((it) => it.opportunity_id !== opportunityId));
      try {
        await dismissMatch(matchId);
        toast('Match dismissed — we will show fewer like this.', 'success');
      } catch {
        setItems(snapshot);
        toast('Could not dismiss match. Try again.', 'error');
      } finally {
        setPendingItems((prev) => {
          const next = new Set(prev);
          next.delete(opportunityId);
          return next;
        });
      }
    },
    [items, toast]
  );

  return (
    <section aria-label="Your opportunities">
      <div className="sticky top-0 z-10 -mx-4 bg-page px-4 pb-3 shadow-sm sm:static sm:mx-0 sm:px-0 sm:pb-0 sm:shadow-none">
        {!hideFilterChips && (
          <div className="flex flex-wrap items-center gap-2 pt-2" role="tablist">
            {FILTER_KEYS.map((f) => {
              const active = f.id === filter;
              const count = counts[f.id];
              return (
                <button
                  key={f.id}
                  role="tab"
                  aria-selected={active}
                  type="button"
                  onClick={() => onSelectFilter(f.id)}
                  className={`min-h-[44px] rounded-full px-3.5 py-1.5 text-sm font-medium transition-colors ${
                    active
                      ? 'bg-navy-900 text-white'
                      : 'border border-gray-300 bg-white text-gray-700 hover:bg-gray-50 dark:border-navy-600 dark:bg-navy-800 dark:text-gray-300 dark:hover:bg-navy-700'
                  }`}
                >
                  {t(f.labelKey)}
                  {count > 0 && <span className="ml-1.5 text-xs opacity-70">({count})</span>}
                </button>
              );
            })}
          </div>
        )}

        {items.length > 0 && !hideFilterChips && (
          <div className="mt-3 flex flex-wrap items-end gap-4">
            <FilterChips filters={feedFilters} onChange={setFeedFilters} t={t} />
            {!preferScoreSort && <SortPicker value={sort} onChange={(v) => setSort(v)} />}
          </div>
        )}
        {items.length > 0 && preferScoreSort && !hideFilterChips && (
          <p className="mt-2 pb-1 text-xs font-medium text-accent-700 dark:text-accent-400">
            Best fit first · {minFitPercent}%+ match · paginated
          </p>
        )}
      </div>

      <div className="space-y-4">
        {hasError ? (
          <div
            role="alert"
            className="rounded-md border border-amber-300 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
          >
            {t('feed.loadError')}
          </div>
        ) : loading && items.length === 0 ? (
          <div className="space-y-3">
            {[1, 2, 3].map((i) => (
              <div
                key={i}
                className="animate-pulse rounded-lg border border-gray-200 bg-white p-4 dark:border-navy-700 dark:bg-navy-900"
              >
                <div className="h-4 w-3/4 rounded bg-gray-100 dark:bg-navy-800" />
                <div className="mt-2 h-3 w-1/2 rounded bg-gray-100 dark:bg-navy-800" />
                <div className="mt-3 flex gap-2">
                  <div className="h-8 w-20 rounded bg-gray-100 dark:bg-navy-800" />
                  <div className="h-8 w-20 rounded bg-gray-100 dark:bg-navy-800" />
                </div>
              </div>
            ))}
          </div>
        ) : filteredItems.length === 0 && items.length > 0 ? (
          <p className="rounded-md border border-gray-200 bg-white p-4 text-sm text-gray-500 dark:border-navy-700 dark:bg-navy-900 dark:text-gray-400">
            No opportunities match your current filters.
          </p>
        ) : items.length === 0 ? (
          <EmptyFeedState filter={filter} t={t} onShowAll={() => onSelectFilter('all')} />
        ) : (
          <>
            <ul className="ds-list">
              {shortlist.visible.map((it) => (
                <OpportunityCard
                  key={it.match_id || it.opportunity_id}
                  item={it}
                  snapshot={snapshots[it.opportunity_id] ?? null}
                  onStar={onStar}
                  onUnstar={onUnstar}
                  onApply={onApply}
                  onDismiss={filter === 'matches' || (it.score ?? 0) > 0 ? onDismiss : undefined}
                  actionsMode={filter === 'matches' ? 'triage' : 'full'}
                  isPending={pendingItems.has(it.opportunity_id)}
                />
              ))}
            </ul>
            {shortlist.locked > 0 && <LockedMatches count={shortlist.locked} />}
            <div className="flex flex-wrap items-center justify-between gap-3 text-xs text-secondary">
              <span className="tabular-nums">
                {shortlist.visible.length} shown
                {preferScoreSort ? ` · ${minFitPercent}%+ fit · highest first` : ''}
              </span>
              {nextCursor && (
                <button
                  type="button"
                  onClick={() => void load(filter, nextCursor)}
                  className="min-h-[44px] rounded-lg border border-muted-strong bg-surface px-4 py-2 text-sm font-medium text-main hover:bg-surface-hover"
                  disabled={loading}
                >
                  {loading ? t('common.loading') : t('cta.loadMore')}
                </button>
              )}
            </div>
          </>
        )}
      </div>
    </section>
  );
}
