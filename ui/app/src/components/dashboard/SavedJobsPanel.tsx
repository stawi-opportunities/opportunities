import { useCallback, useEffect, useRef, useState } from 'react';
import {
  fetchOpportunities,
  starOpportunity,
  SavedJobsLimitError,
  unstarOpportunity,
  type FeedItem,
} from '@/api/candidates';
import { fetchSnapshot } from '@/api/snapshot';
import type { OpportunitySnapshot as ApiSnapshot } from '@/types/snapshot';
import { OpportunityCard, type OpportunitySnapshot } from '@/components/OpportunityCard';
import { feedItemToSnapshot, toCardSnapshot } from './cardSnapshot';
import { useI18n } from '@/i18n/I18nProvider';
import { useToast } from '@/hooks/useToast';
import { openApplyAndTrack } from '@/utils/apply';
import { canDirectApply, savedJobsRemaining, type TierAccess } from '@/utils/freeTier';
import { Button } from '@/components/ui/Button';
import { EmptyState, ErrorState, SkeletonRows } from '@/components/ui/States';

/** Upper bound on pages read, so a broken cursor can never loop forever. */
const MAX_SAVED_PAGES = 20;

/**
 * Every saved job, across pages: the count and the free-plan cap are about
 * all of them, not the first page.
 */
export async function fetchAllSaved(): Promise<FeedItem[]> {
  const out: FeedItem[] = [];
  const seen = new Set<string>();
  let cursor: string | undefined;
  for (let i = 0; i < MAX_SAVED_PAGES; i++) {
    const page = await fetchOpportunities({ filter: 'starred', limit: 50, cursor });
    for (const it of page.items) {
      if (seen.has(it.opportunity_id)) continue;
      seen.add(it.opportunity_id);
      out.push(it);
    }
    if (!page.next_cursor || page.next_cursor === cursor || page.items.length === 0) break;
    cursor = page.next_cursor;
  }
  return out;
}

export function SavedJobsPanel({
  tier,
  onUpgrade,
}: {
  /** Free-tier limits; omit for unrestricted. */
  tier?: TierAccess;
  onUpgrade?: () => void;
} = {}) {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const [items, setItems] = useState<FeedItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [snapshots, setSnapshots] = useState<Record<string, OpportunitySnapshot | null>>({});
  const [pendingItems, setPendingItems] = useState<Set<string>>(new Set());
  const snapshotTried = useRef<Set<string>>(new Set());
  // The server refused a save past the free cap (402 saved_jobs_limit).
  const [capHit, setCapHit] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    setHasError(false);
    try {
      const saved = await fetchAllSaved();
      // Everything in this panel is saved, whatever the row's flag says, so the
      // card offers "remove" rather than a "save" that would do nothing.
      setItems(saved.map((it) => ({ ...it, starred: true })));
      // Cards come from the feed rows (like ApplicationsPanel); only rows the
      // feed could not enrich fall back to the public snapshot below.
      const map: Record<string, OpportunitySnapshot | null> = {};
      for (const it of saved) {
        const card = feedItemToSnapshot(it);
        if (card) map[it.opportunity_id] = card;
      }
      setSnapshots(map);
    } catch {
      setHasError(true);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    // Only rows the feed did not enrich (no title), each fetched once.
    const ids = items
      .filter((it) => !it.title && !snapshotTried.current.has(it.opportunity_id))
      .map((it) => it.opportunity_id);
    if (ids.length === 0) return;
    ids.forEach((id) => snapshotTried.current.add(id));
    let cancelled = false;
    (async () => {
      const results = await Promise.allSettled(
        ids.map((id) => {
          const row = items.find((i) => i.opportunity_id === id);
          return fetchSnapshot(row?.slug || id);
        })
      );
      if (cancelled) return;
      const map: Record<string, OpportunitySnapshot | null> = {};
      ids.forEach((id, i) => {
        const r = results[i] as PromiseFulfilledResult<ApiSnapshot | null> | PromiseRejectedResult;
        const snap = r.status === 'fulfilled' ? r.value : null;
        const card = toCardSnapshot(snap);
        if (card) map[id] = card;
      });
      setSnapshots((prev) => ({ ...prev, ...map }));
    })();
    return () => {
      cancelled = true;
    };
  }, [items]);

  const onUnstar = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const snapshot = items;
      setItems((prev) => prev.filter((it) => it.opportunity_id !== id));
      try {
        await unstarOpportunity(id);
        // A slot is free again: the cap message no longer applies.
        setCapHit(false);
        toast('Removed from saved.', 'success');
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
    [items, toast, t]
  );

  // Re-save (e.g. a row whose saved flag was cleared by a failed unstar).
  const onStar = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const before = items;
      setItems((prev) =>
        prev.map((it) => (it.opportunity_id === id ? { ...it, starred: true } : it))
      );
      try {
        await starOpportunity(id);
        toast('Saved.', 'success');
      } catch (err) {
        setItems(before);
        if (err instanceof SavedJobsLimitError) setCapHit(true);
        else toast('Failed to save.', 'error');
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
      const result = await openApplyAndTrack(id, row?.apply_url, {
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
      if (result === 'no_url') {
        /* toast already shown */
      }
      setPendingItems((prev) => {
        const next = new Set(prev);
        next.delete(id);
        return next;
      });
    },
    [items, toast]
  );

  const remaining = tier ? savedJobsRemaining(items.length, tier) : null;
  const limit = tier && !tier.paid ? tier.limits.savedJobsLimit : null;

  const header = (
    <div className="mb-5">
      <h2 className="text-2xl font-bold">Saved jobs</h2>
      <p className="mt-1 text-secondary">
        Jobs you starred to come back to. Applied ones also show under Applications.
      </p>
    </div>
  );

  if (hasError) {
    return (
      <div>
        {header}
        <ErrorState
          title="We couldn't load your saved jobs"
          action={
            <Button size="sm" onClick={() => void load()}>
              Try again
            </Button>
          }
        >
          Check your connection and try again.
        </ErrorState>
      </div>
    );
  }

  if (loading) {
    return (
      <div>
        {header}
        <div className="rounded-xl border border-muted bg-surface px-4 sm:px-5">
          <SkeletonRows count={3} label="Loading saved jobs" />
        </div>
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div>
        {header}
        <EmptyState
          title="Nothing saved yet"
          action={
            <Button as="a" href="/dashboard/#matches" size="sm">
              Go to your shortlist
            </Button>
          }
        >
          Tap Save on any job to keep it here.
          {limit != null && ` The free plan keeps up to ${limit}.`}
        </EmptyState>
      </div>
    );
  }

  return (
    <div>
      {header}
      <p className="meta mb-3" data-testid="saved-count">
        {limit != null ? `${items.length} of ${limit} saved` : `${items.length} saved`}
      </p>
      {(capHit || remaining === 0) && limit != null && (
        <div
          className="callout mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between"
          role="status"
        >
          <p>
            You&apos;ve saved {limit} jobs, the most the free plan keeps. Remove one to save
            another, or upgrade for unlimited saves.
          </p>
          {onUpgrade && (
            <Button size="sm" variant="secondary" className="shrink-0" onClick={onUpgrade}>
              See plans
            </Button>
          )}
        </div>
      )}
      <ul className="ds-list">
        {items.map((it) => (
          <OpportunityCard
            key={it.opportunity_id}
            item={it}
            snapshot={snapshots[it.opportunity_id] ?? null}
            onStar={onStar}
            onUnstar={onUnstar}
            onApply={onApply}
            actionsMode={tier && !canDirectApply(tier) ? 'triage' : 'full'}
            isPending={pendingItems.has(it.opportunity_id)}
          />
        ))}
      </ul>
    </div>
  );
}
