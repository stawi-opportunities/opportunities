import { useCallback, useEffect, useMemo, useState } from 'react';
import { FREE_TIER } from '@design/brand';
import {
  SavedJobsLimitError,
  fetchOpportunities,
  setApplicationStage,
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
import { SiteApplications } from './SiteApplications';
import {
  CHANNELS,
  STAGES,
  isChannel,
  migrateLocalStages,
  stageLabel,
  stageOfApplication,
  type ApplicationStage,
  type ApplyChannel,
} from '@/utils/applicationStages';

/**
 * Applications: those sent on Stawi CV (Hire jobs and free posts) and the
 * feed's pipeline of outside applications.
 */
export function ApplicationsPanel() {
  return (
    <div className="space-y-8">
      <SiteApplications />
      <FeedApplications />
    </div>
  );
}

/** Moves stages older versions kept in this browser to the server, once per page load. */
let migration: Promise<void> | null = null;
function migrateOnce(): Promise<void> {
  migration ??= migrateLocalStages((id, stage) =>
    setApplicationStage(id, { stage, if_unset: true })
  ).catch(() => undefined);
  return migration;
}

/**
 * Applications pipeline by stage. The seeker moves each one on as they hear
 * back and says how they applied (online, by phone, in person); both are
 * saved to their account.
 */
function FeedApplications() {
  const { t } = useI18n();
  const { push: toast } = useToast();
  const [items, setItems] = useState<FeedItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [hasError, setHasError] = useState(false);
  const [snapshots, setSnapshots] = useState<Record<string, OpportunitySnapshot | null>>({});
  const [pendingItems, setPendingItems] = useState<Set<string>>(new Set());
  const [savingStage, setSavingStage] = useState<Set<string>>(new Set());
  // A changed card moves to another column and remounts; put keyboard focus
  // back on the control the seeker just used.
  const [refocusId, setRefocusId] = useState<string | null>(null);
  useEffect(() => {
    if (!refocusId) return;
    const el = document.getElementById(refocusId);
    if (el && document.activeElement !== el) el.focus();
    setRefocusId(null);
  }, [refocusId, items]);

  useEffect(() => {
    let mounted = true;
    (async () => {
      setLoading(true);
      setHasError(false);
      try {
        await migrateOnce();
        const page = await fetchOpportunities({ filter: 'applied' });
        if (!mounted) return;
        setItems(page.items);
        const map: Record<string, OpportunitySnapshot | null> = {};
        for (const it of page.items) {
          map[it.opportunity_id] = feedItemToSnapshot(it);
        }
        setSnapshots(map);
      } catch {
        if (!mounted) return;
        setHasError(true);
      } finally {
        if (mounted) setLoading(false);
      }
    })();
    return () => {
      mounted = false;
    };
  }, []);

  useEffect(() => {
    const ids = items
      .filter(
        (it) => !it.title && (!(it.opportunity_id in snapshots) || !snapshots[it.opportunity_id])
      )
      .map((it) => it.opportunity_id);
    if (ids.length === 0) return;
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
        map[id] = toCardSnapshot(snap);
      });
      setSnapshots((prev) => ({ ...prev, ...map }));
    })();
    return () => {
      cancelled = true;
    };
  }, [items, snapshots]);

  const byStage = useMemo(() => {
    const map = new Map<ApplicationStage, FeedItem[]>();
    for (const s of STAGES) map.set(s.id, []);
    for (const it of items) map.get(stageOfApplication(it.application))!.push(it);
    return map;
  }, [items]);

  const saveApplication = async (
    opportunityId: string,
    change: { stage?: ApplicationStage; channel?: ApplyChannel },
    done: string
  ) => {
    // Roll back only this application's own fields, so a failure never
    // undoes what changed on other cards meanwhile.
    const prevApp = items.find((it) => it.opportunity_id === opportunityId)?.application;
    const undo = { stage: prevApp?.stage, channel: prevApp?.channel };
    setSavingStage((prev) => new Set(prev).add(opportunityId));
    setItems((prev) =>
      prev.map((it) =>
        it.opportunity_id === opportunityId && it.application
          ? { ...it, application: { ...it.application, ...change } }
          : it
      )
    );
    try {
      await setApplicationStage(opportunityId, change);
      toast(done, 'success');
    } catch {
      // The card moves back; keep focus on the control that was used.
      const used = document.activeElement?.id;
      if (used) setRefocusId(used);
      setItems((prev) =>
        prev.map((it) =>
          it.opportunity_id === opportunityId && it.application
            ? { ...it, application: { ...it.application, ...undo } }
            : it
        )
      );
      toast('Could not save that. Check your connection and try again.', 'error');
    } finally {
      setSavingStage((prev) => {
        const next = new Set(prev);
        next.delete(opportunityId);
        return next;
      });
    }
  };

  const onStageChange = (opportunityId: string, stage: ApplicationStage) =>
    saveApplication(opportunityId, { stage }, `Moved to ${stageLabel(stage)}.`);

  const onChannelChange = (opportunityId: string, channel: ApplyChannel) =>
    saveApplication(opportunityId, { channel }, 'Saved how you applied.');

  const onStar = useCallback(
    async (id: string) => {
      setPendingItems((prev) => new Set(prev).add(id));
      const snapshot = items;
      setItems((prev) =>
        prev.map((it) => (it.opportunity_id === id ? { ...it, starred: true } : it))
      );
      try {
        await starOpportunity(id);
      } catch (err) {
        setItems(snapshot);
        // The free plan's saved-jobs cap (402) is a limit, not a failure.
        if (err instanceof SavedJobsLimitError) {
          toast(
            `You've saved ${FREE_TIER.savedJobsLimit} jobs, the free plan's limit. Remove one in Saved, or see plans to save more.`,
            'info'
          );
        } else {
          toast('Failed to save.', 'error');
        }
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

  if (hasError) {
    return (
      <div
        role="alert"
        className="rounded-md border border-warning/30 bg-warning-soft p-4 text-sm text-warning-ink"
      >
        {t('feed.loadError')}
      </div>
    );
  }

  if (loading) {
    return (
      <div className="space-y-3">
        {[1, 2, 3].map((i) => (
          <div key={i} className="animate-pulse rounded-lg border border-muted bg-surface p-4">
            <div className="h-4 w-3/4 rounded bg-surface-hover" />
          </div>
        ))}
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div className="rounded-lg border border-muted bg-surface p-8 text-center">
        <h2 className="text-base font-semibold text-main">Application pipeline</h2>
        <p className="mt-2 text-sm text-secondary">
          Jobs you apply for show here, so you can keep track of each one: applied, interview,
          offer. Start from your shortlist.
        </p>
        <a
          href="/dashboard/#matches"
          className="mt-4 inline-block text-sm font-medium text-brand-ink hover:text-brand-ink"
        >
          Go to your shortlist →
        </a>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div>
        <h2 className="text-lg font-semibold text-main">Application pipeline</h2>
        <p className="mt-1 text-sm text-secondary">
          {items.length} application{items.length === 1 ? '' : 's'}. Move each one on as you hear
          back. Saved to your account, so you see it on any phone or computer.
        </p>
      </div>

      <div className="flex flex-col gap-3 lg:flex-row lg:overflow-x-auto lg:pb-2">
        {STAGES.map((col) => {
          const colItems = byStage.get(col.id) ?? [];
          return (
            <section
              key={col.id}
              aria-labelledby={`stage-col-${col.id}`}
              data-testid={`stage-column-${col.id}`}
              className={`${colItems.length === 0 ? 'hidden lg:flex' : 'flex'} w-full flex-col rounded-lg border border-muted bg-surface-muted/40 lg:w-[280px] lg:shrink-0`}
            >
              <div className="flex items-center justify-between border-b border-muted px-3 py-2">
                <h3 id={`stage-col-${col.id}`} className="text-sm font-semibold text-main">
                  {col.label}
                </h3>
                <span className="rounded-full bg-surface px-2 py-0.5 text-xs tabular-nums text-secondary">
                  {colItems.length}
                </span>
              </div>
              <ul className="flex flex-col gap-2 p-2 lg:max-h-[70vh] lg:overflow-y-auto">
                {colItems.length === 0 && (
                  <li className="px-2 py-6 text-center text-xs text-secondary">None</li>
                )}
                {colItems.map((it) => {
                  const stage = stageOfApplication(it.application);
                  const channel = isChannel(it.application?.channel) ? it.application.channel : '';
                  const title = it.title || snapshots[it.opportunity_id]?.title || 'this job';
                  const saving = savingStage.has(it.opportunity_id);
                  return (
                    <li
                      key={it.opportunity_id}
                      className="rounded-lg bg-surface shadow-sm"
                      data-testid="application-item"
                    >
                      <OpportunityCard
                        item={{
                          ...it,
                          application: it.application
                            ? { ...it.application, status: stage }
                            : it.application,
                        }}
                        snapshot={snapshots[it.opportunity_id] ?? null}
                        onStar={onStar}
                        onUnstar={onUnstar}
                        onApply={onApply}
                        isPending={pendingItems.has(it.opportunity_id)}
                      />
                      <div className="grid grid-cols-1 gap-2 border-t border-muted px-3 py-2 sm:grid-cols-2 lg:grid-cols-1">
                        <label className="flex flex-col gap-1 text-xs font-medium text-secondary">
                          Where it stands
                          <select
                            aria-label={`Where it stands: ${title}`}
                            className="min-h-[44px] w-full rounded-md border border-muted bg-surface px-2 text-sm text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-page"
                            id={`stage-${it.opportunity_id}`}
                            value={stage}
                            aria-disabled={saving || undefined}
                            onChange={(e) => {
                              if (saving) return;
                              setRefocusId(e.target.id);
                              onStageChange(it.opportunity_id, e.target.value as ApplicationStage);
                            }}
                          >
                            {STAGES.map((s) => (
                              <option key={s.id} value={s.id}>
                                {s.label}
                              </option>
                            ))}
                          </select>
                        </label>
                        <label className="flex flex-col gap-1 text-xs font-medium text-secondary">
                          How you applied
                          <select
                            aria-label={`How you applied: ${title}`}
                            className="min-h-[44px] w-full rounded-md border border-muted bg-surface px-2 text-sm text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-page"
                            value={channel}
                            id={`how-${it.opportunity_id}`}
                            aria-disabled={saving || undefined}
                            onChange={(e) => {
                              if (saving) return;
                              setRefocusId(e.target.id);
                              onChannelChange(it.opportunity_id, e.target.value as ApplyChannel);
                            }}
                          >
                            {channel === '' && <option value="">Choose…</option>}
                            {CHANNELS.map((c) => (
                              <option key={c.id} value={c.id}>
                                {c.label}
                              </option>
                            ))}
                          </select>
                        </label>
                      </div>
                    </li>
                  );
                })}
              </ul>
            </section>
          );
        })}
      </div>
    </div>
  );
}
