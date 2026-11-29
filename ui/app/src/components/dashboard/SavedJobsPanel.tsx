import { useCallback, useEffect, useRef, useState } from 'react';
import {
  fetchOpportunities,
  starOpportunity,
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

export function SavedJobsPanel() {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const [items, setItems] = useState<FeedItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [snapshots, setSnapshots] = useState<Record<string, OpportunitySnapshot | null>>({});
  const [pendingItems, setPendingItems] = useState<Set<string>>(new Set());
  const snapshotTried = useRef<Set<string>>(new Set());

  const load = useCallback(async () => {
    setLoading(true);
    setHasError(false);
    try {
      const page = await fetchOpportunities({ filter: 'starred' });
      // Everything in this panel is saved, whatever the row's flag says, so the
      // card offers "remove" rather than a "save" that would do nothing.
      setItems(page.items.map((it) => ({ ...it, starred: true })));
      // Cards come from the feed rows (like ApplicationsPanel); only rows the
      // feed could not enrich fall back to the public snapshot below.
      const map: Record<string, OpportunitySnapshot | null> = {};
      for (const it of page.items) {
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
      } catch {
        setItems(before);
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

  // Header always shown when we have a clean shell
  const header = (
    <div className="mb-4">
      <h2 className="text-lg font-semibold text-main">Saved for later</h2>
      <p className="mt-1 text-sm text-secondary">
        Bookmarks only — not the same as scored Matches. Star roles from Matches or Browse, then
        apply when ready. Applied roles also appear under Applications.
      </p>
    </div>
  );

  if (hasError) {
    return (
      <div>
        {header}
        <div
          role="alert"
          className="rounded-md border border-amber-300 bg-amber-50 p-4 text-sm text-amber-800 dark:border-amber-700 dark:bg-amber-900/20 dark:text-amber-300"
        >
          {t('feed.loadError')}
        </div>
      </div>
    );
  }

  if (loading) {
    return (
      <div>
        {header}
        <div className="space-y-3">
          {[1, 2, 3].map((i) => (
            <div key={i} className="animate-pulse rounded-lg border border-muted bg-surface p-4">
              <div className="h-4 w-3/4 rounded bg-surface-hover" />
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div>
        {header}
        <div className="rounded-lg border border-muted bg-surface p-8 text-center">
          <p className="text-sm text-secondary">
            No saved roles yet. Star a match to park it here.
          </p>
          <a
            href="/dashboard/#matches"
            className="mt-4 inline-block text-sm font-medium text-accent-600 hover:text-accent-700"
          >
            Back to matches →
          </a>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-3">
      {header}
      <p className="text-sm text-secondary">{items.length} saved</p>
      <ul className="space-y-3">
        {items.map((it) => (
          <OpportunityCard
            key={it.opportunity_id}
            item={it}
            snapshot={snapshots[it.opportunity_id] ?? null}
            onStar={onStar}
            onUnstar={onUnstar}
            onApply={onApply}
            isPending={pendingItems.has(it.opportunity_id)}
          />
        ))}
      </ul>
    </div>
  );
}
