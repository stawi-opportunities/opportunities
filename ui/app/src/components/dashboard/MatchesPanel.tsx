import { useCallback, useEffect, useState } from 'react';
import type { PlanId } from '@/utils/plans';
import { preferenceMissingLabels } from '@/utils/profileReadiness';
import { OpportunitiesFeed } from '@/components/OpportunitiesFeed';
import { FitThresholdSlider } from '@/components/dashboard/FitThresholdSlider';
import { refreshMyMatches, type MatchRefreshResult } from '@/api/candidates';
import { useToast } from '@/hooks/useToast';
import { useI18n } from '@/i18n/I18nProvider';
import { fill } from '@/i18n/fill';
import { SubscribePrompt } from '@/components/dashboard/SubscribePrompt';
import { Button } from '@/components/ui/Button';
import { EmptyState, SkeletonRows } from '@/components/ui/States';
import { EmptyShortlist } from './EmptyShortlist';
import { LocationNudgeNotice } from '@/components/feedback/LocationNudgeNotice';
import { MatchesBoardLinks } from '@/components/external/MatchesBoardLinks';
import { alertTimingText, type TierAccess } from '@/utils/freeTier';
import {
  DEFAULT_MIN_FIT_PERCENT,
  readStoredMinFitPercent,
  writeStoredMinFitPercent,
} from '@/utils/matchScore';

function emptyReasonMessage(res: MatchRefreshResult): string {
  // rate_limited is current; weekly_cap / daily_cap are legacy server reasons.
  if (res.reason === 'rate_limited' || res.reason === 'weekly_cap' || res.reason === 'daily_cap') {
    return res.proof
      ? 'Free search used for today. Subscribe for more Find matches, or try again tomorrow.'
      : 'Search limit reached for today. Try again tomorrow.';
  }
  switch (res.reason) {
    case 'no_inventory':
      return 'No recent roles matched your filters yet. Widen locations/roles under CV → Match preferences.';
    case 'below_threshold':
      return 'Roles were found but none scored at 70%+ match quality. Improve your CV or widen preferences, then try again.';
    case 'need_cv':
      return 'Add the job you want under Your work and preferences, then run Find matches.';
    default:
      return 'Match search complete — no new roles above your 70% quality floor yet. Update preferences under CV, then re-run.';
  }
}

/** Prefer server problem detail when refresh fails for a real system error. */
function refreshErrorMessage(err: unknown): string {
  const raw = err instanceof Error ? err.message : String(err);
  if (/embedding_unavailable|could not build match embedding/i.test(raw)) {
    return 'Match embedding is temporarily unavailable. Your CV is saved — try Find matches again in a moment.';
  }
  if (/no_embedding|upload a CV/i.test(raw)) {
    return 'Add the job you want under Your work and preferences so we can match jobs to you.';
  }
  const jsonStart = raw.indexOf('{');
  if (jsonStart >= 0) {
    try {
      const parsed = JSON.parse(raw.slice(jsonStart)) as { detail?: string; title?: string };
      if (parsed.detail?.trim()) return parsed.detail.trim();
    } catch {
      /* ignore */
    }
  }
  return 'Could not refresh matches. Try again in a moment.';
}

/**
 * Matches page — scored shortlist + Find matches only.
 * CV upload / preference editing live on the CV hub; this panel only probes
 * for a missing CV when match is not yet possible (or the server says so).
 */
export function MatchesPanel({
  freeProof = false,
  queued: queuedProp,
  delivered: deliveredProp,
  subQueryError = false,
  subLoading = false,
  onUpgrade,
  /** CV file or capabilities on file — false only blocks with upload guidance. */
  cvPresent = true,
  /** Preference gaps (salary, countries, …) — soft tip only, never “upload CV”. */
  preferenceMissing = [] as string[],
  tier,
  welcome = false,
}: {
  /** Just finished onboarding: greet them with their first matches. */
  welcome?: boolean;
  /** Subscription access + free-tier limits; omit for unrestricted. */
  tier?: TierAccess;
  /** Kept for parent API compatibility; feed is uncapped for paid plans. */
  plan: PlanId;
  freeProof?: boolean;
  queued: number | null;
  delivered: number | null;
  subQueryError?: boolean;
  subLoading?: boolean;
  onUpgrade?: () => void;
  cvPresent?: boolean;
  preferenceMissing?: string[];
}) {
  const { push: toast } = useToast();
  const { t } = useI18n();
  const [refreshing, setRefreshing] = useState(false);
  const [refreshKey, setRefreshKey] = useState(0);
  const [minFitPercent, setMinFitPercent] = useState(DEFAULT_MIN_FIT_PERCENT);

  // Hydrate slider from localStorage after mount (SSR-safe).
  useEffect(() => {
    setMinFitPercent(readStoredMinFitPercent());
  }, []);

  const onMinFitChange = useCallback((pct: number) => {
    setMinFitPercent(pct);
    writeStoredMinFitPercent(pct);
  }, []);

  const queued = queuedProp ?? 0;
  const delivered = deliveredProp ?? 0;

  const [lastReason, setLastReason] = useState<string | null>(null);
  // Matches arrived (e.g. after a widening) before the parent's count did.
  const [shortlistFilled, setShortlistFilled] = useState(false);
  const onEmptyChange = useCallback((empty: boolean) => setShortlistFilled(!empty), []);
  const [autoKickDone, setAutoKickDone] = useState(false);
  const limited = Boolean(tier && !tier.paid);
  const freeMatchCount = tier?.limits.visibleMatches ?? 0;

  // Only treat as “need CV” when we truly lack a CV — not incomplete preferences.
  const needsCvUpload = !cvPresent || lastReason === 'need_cv';
  const prefLabels = preferenceMissingLabels(preferenceMissing);

  const runRefresh = useCallback(
    async (silent: boolean) => {
      setRefreshing(true);
      try {
        const res = await refreshMyMatches();
        setLastReason(res.reason ?? null);
        if (!silent) {
          if (res.matches_written > 0) {
            toast(
              `Found ${res.matches_written} new match${res.matches_written === 1 ? '' : 'es'}.`,
              'success'
            );
          } else {
            toast(emptyReasonMessage(res), 'info');
          }
        }
        setRefreshKey((k) => k + 1);
      } catch (err) {
        const msg = err instanceof Error ? err.message : String(err);
        if (/no_embedding|need_cv|upload a CV/i.test(msg)) {
          setLastReason('need_cv');
        } else {
          setLastReason('error');
        }
        if (!silent) {
          toast(refreshErrorMessage(err), 'error');
        }
      } finally {
        setRefreshing(false);
      }
    },
    [toast]
  );

  useEffect(() => {
    if (subLoading) return;
    if (autoKickDone) return;
    // Free seekers get no on-demand match run (server answers
    // subscription_required); their shortlist comes from background matching.
    if (limited) {
      setAutoKickDone(true);
      return;
    }
    if (queued > 0) {
      setAutoKickDone(true);
      return;
    }
    // Only auto-kick when we have a CV signal; otherwise Matches would only
    // get need_cv noise. User can still press Find matches if they know better.
    setAutoKickDone(true);
    if (!cvPresent) return;
    void runRefresh(true);
  }, [subLoading, queued, runRefresh, autoKickDone, cvPresent, limited]);

  const freePageSize = tier ? tier.limits.visibleMatches + tier.limits.lockedPreview + 1 : 15;

  if (subLoading && queuedProp === null && deliveredProp === null) {
    return (
      <div className="ds-stack">
        <PanelHeading />
        <div className="rounded-xl border border-muted bg-surface px-4 sm:px-5">
          <SkeletonRows count={3} label={t('matches.loadingShortlist')} />
        </div>
      </div>
    );
  }

  return (
    <div className="ds-stack">
      {welcome && (
        <div
          className="rounded-xl bg-brand-soft px-4 py-4 sm:px-5"
          role="status"
          data-testid="welcome-matches"
        >
          <p className="text-lg font-bold text-main">{t('matches.welcomeTitle')}</p>
          <p className="mt-0.5 text-sm text-main">
            {limited ? t('matches.welcomeBodyLimited') : t('matches.welcomeBody')}
          </p>
        </div>
      )}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <PanelHeading />
        {!limited && (
          <Button
            type="button"
            variant="primary"
            loading={refreshing}
            onClick={() => void runRefresh(false)}
          >
            {refreshing ? t('matches.searching') : t('matches.findNew')}
          </Button>
        )}
      </div>

      {!limited && (
        <p className="meta -mt-3">
          {fill(t('matches.meta'), { queued, delivered, fit: minFitPercent })}
        </p>
      )}

      {limited && tier && (
        <div
          className="flex flex-col gap-3 rounded-xl bg-brand-soft px-4 py-4 sm:flex-row sm:items-center sm:justify-between sm:px-5"
          data-testid="free-plan-note"
        >
          <div>
            <p className="font-semibold text-main">
              {fill(
                t(
                  freeMatchCount === 1 ? 'matches.freePlanNoteOne' : 'matches.freePlanNote',
                  freeMatchCount === 1
                    ? "You're on the free plan: your top 1 match."
                    : "You're on the free plan: your top {count} matches."
                ),
                { count: freeMatchCount }
              )}
            </p>
            <p className="mt-0.5 text-sm text-main">{alertTimingText(tier)}</p>
          </div>
          {onUpgrade ? (
            <Button type="button" variant="secondary" size="sm" onClick={onUpgrade}>
              {t('matches.comparePlans')}
            </Button>
          ) : (
            <Button as="a" href="/pricing/" variant="secondary" size="sm">
              {t('matches.comparePlans')}
            </Button>
          )}
        </div>
      )}

      {!limited && <FitThresholdSlider value={minFitPercent} onChange={onMinFitChange} />}

      {(queued > 0 || shortlistFilled) && (
        <LocationNudgeNotice onReset={() => setRefreshKey((k) => k + 1)} />
      )}

      {needsCvUpload && (
        <div role="status" className="callout-warn">
          <p className="font-semibold">{t('matches.needCvTitle')}</p>
          <p className="mt-1">{t('matches.needCvBody')}</p>
          <Button as="a" href="/dashboard/#cv" size="sm" className="mt-3">
            {t('matches.needCvAction')}
          </Button>
        </div>
      )}

      {!needsCvUpload && prefLabels.length > 0 && queued === 0 && (
        <p role="status" className="callout">
          Tip: add {prefLabels.slice(0, 3).join(', ')}
          {prefLabels.length > 3 ? '…' : ''} under{' '}
          <a href="/dashboard/#cv" className="link">
            CV and preferences
          </a>{' '}
          for sharper matches.
        </p>
      )}

      {subQueryError && (
        <p role="status" className="callout">
          {t('matches.planCheckError')}
        </p>
      )}

      {queued === 0 && !needsCvUpload && !shortlistFilled && (
        <EmptyState
          title={t('matches.noMatches')}
          action={
            limited ? (
              <Button as="a" href="/jobs/" size="sm">
                {t('matches.searchJobs')}
              </Button>
            ) : (
              <Button
                type="button"
                size="sm"
                loading={refreshing}
                onClick={() => void runRefresh(false)}
              >
                {refreshing ? t('matches.searching') : t('matches.findNew')}
              </Button>
            )
          }
        >
          {lastReason === 'error'
            ? t('matches.emptyError')
            : lastReason === 'rate_limited'
              ? emptyReasonMessage({
                  ok: true,
                  matches_written: 0,
                  opps_scanned: 0,
                  reason: lastReason,
                  proof: freeProof,
                })
              : null}
          {lastReason !== 'error' && (
            <EmptyShortlist
              reloadToken={refreshKey}
              onEmptyChange={onEmptyChange}
              onWidened={() => setRefreshKey((k) => k + 1)}
            />
          )}
        </EmptyState>
      )}

      <OpportunitiesFeed
        key={refreshKey}
        initialFilter="matches"
        preferScoreSort
        hideFilterChips
        pageSize={limited ? freePageSize : 15}
        minFitPercent={limited ? DEFAULT_MIN_FIT_PERCENT : minFitPercent}
        tier={tier}
        onUpgrade={onUpgrade}
      />

      {/* After the first matches: the subscription step (free seekers only). */}
      {limited && tier && (
        <SubscribePrompt tier={tier} welcome={welcome} onComparePlans={onUpgrade} />
      )}

      <MatchesBoardLinks />
    </div>
  );
}

function PanelHeading() {
  const { t } = useI18n();
  return (
    <div className="min-w-0">
      <h2 className="text-2xl font-bold">{t('matches.title')}</h2>
      <p className="mt-1 max-w-2xl text-secondary">{t('matches.subtitle')}</p>
    </div>
  );
}
