import { useEffect, useRef } from 'react';
import type { FeedItem } from '@/api/candidates';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';
import { useAuth } from '@/providers/AuthProvider';
import { useSubscription } from '@/hooks/useSubscription';
import { Icon } from '@/components/ui/Icon';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { DeadlineDate } from '@/components/ui/DeadlineDate';
import { getTypeMeta } from '@/constants/opportunityTypes';
import { isClosed, urgencyForDeadline } from '@/utils/deadline';
import { scoreToPercent, whyMatched } from '@/utils/matchScore';
import { opportunityHref } from '@/utils/opportunityHref';
import { MatchFeedbackControls } from '@/components/feedback/MatchFeedbackControls';
import { FitExplanationView } from '@/components/FitExplanationView';
import { useMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToast } from '@/hooks/useToast';

function detailUrl(snapshot: OpportunitySnapshot): string {
  return opportunityHref(snapshot.kind, snapshot.slug) ?? '';
}

export interface OpportunitySnapshot {
  title: string;
  company?: string;
  location?: string;
  posted_at?: string;
  deadline?: string;
  salary_min?: number;
  salary_max?: number;
  currency?: string;
  kind?: string;
  id?: string;
  slug?: string;
  has_how_to_apply?: boolean;
  apply_url?: string;
}

/**
 * `triage` — match shortlist: Save + Dismiss only; body opens the listing.
 * `full` — apply/save (and optional dismiss) for saved, applications, mixed feeds.
 */
export type OpportunityCardActionsMode = 'full' | 'triage';

interface Props {
  item: FeedItem;
  snapshot: OpportunitySnapshot | null;
  onStar: (opportunityId: string) => void;
  onUnstar: (opportunityId: string) => void;
  onApply?: (opportunityId: string) => void;
  onDismiss?: (matchId: string, opportunityId: string) => void;
  isPending?: boolean;
  actionsMode?: OpportunityCardActionsMode;
  /** Free tier may hide the fit score (ui/data/free_tier.json fitScore). */
  showScore?: boolean;
  /**
   * Match shortlist: offer "Good match" / "Not for me" (shown only once the
   * feedback endpoint is known to exist; it then replaces Dismiss).
   */
  showFeedback?: boolean;
}

const STATUS_KEYS: Record<string, StringKey> = {
  applied: 'status.applied',
  responded: 'status.responded',
  interview: 'status.interview',
  offer: 'status.offer',
  rejected: 'status.rejected',
  hired: 'status.hired',
};

export function OpportunityCard({
  item,
  snapshot,
  onStar,
  onUnstar,
  onApply,
  onDismiss,
  isPending,
  actionsMode = 'full',
  showScore = true,
  showFeedback = false,
}: Props) {
  const { t } = useI18n();
  const { hasSession } = useAuth();
  const sub = useSubscription();
  const st = sub.data?.status;
  const active = hasSession && (st === 'active' || st === 'trial');
  const title = snapshot?.title ?? item.opportunity_id;
  const company = snapshot?.company ?? '';
  const location = snapshot?.location ?? '';
  // The server says the job ended (closed early, withdrawn or past its
  // deadline), or the deadline passed since this list was loaded. Its page is
  // gone, so the card keeps no link and no way to apply.
  const pastDeadline = isClosed(snapshot?.deadline);
  const ended = item.ended === true || pastDeadline;
  const isNew =
    !ended && snapshot?.posted_at
      ? Date.now() - new Date(snapshot.posted_at).getTime() < 24 * 60 * 60 * 1000
      : false;
  const closingUrgency = urgencyForDeadline(snapshot?.deadline);
  const isClosingSoon =
    !ended &&
    (closingUrgency === 'today' || closingUrgency === 'urgent' || closingUrgency === 'soon');
  const matchPct = ended ? null : scoreToPercent(item.score);
  const isMatched = matchPct != null && matchPct > 0;
  // The matcher's own reason when it gave one (it carries no score); else
  // the score band line where scores are shown.
  const why = ended ? null : item.reason?.trim() || (showScore ? whyMatched(item.score) : null);
  const canDismiss = Boolean(item.match_id && onDismiss);
  const typeMeta = snapshot?.kind ? getTypeMeta(snapshot.kind) : null;
  const listingHref = snapshot && !ended ? detailUrl(snapshot) : '';
  const isTriage = actionsMode === 'triage';
  const feedbackOn = useMatchFeedbackStore((s) => showFeedback && s.available === true);
  const hiddenByVote = useMatchFeedbackStore(
    (s) => feedbackOn && s.votes[item.opportunity_id]?.vote === 'not_for_me'
  );
  const undoTo = useMatchFeedbackStore((s) => s.undoTo[item.opportunity_id]);
  const restoreVote = useMatchFeedbackStore((s) => s.restore);
  const undoSaving = useMatchFeedbackStore((s) => s.saving[item.opportunity_id] === true);
  const { push: pushToast } = useToast();
  const undoRef = useRef<HTMLButtonElement>(null);
  // Collapsing the card removes the "Not for me" button that had focus:
  // hand focus to the line's Undo so a keyboard user is not dropped to the
  // top of the page and can take the vote back at once.
  useEffect(() => {
    if (!hiddenByVote || typeof document === 'undefined') return;
    const active = document.activeElement;
    if (!active || active === document.body) undoRef.current?.focus();
  }, [hiddenByVote]);

  const meta = (
    <>
      <div className="flex flex-wrap items-center gap-1.5">
        {ended && <Badge variant="neutral">{t('card.ended')}</Badge>}
        {isNew && <Badge variant="success">{t('card.new')}</Badge>}
        {isClosingSoon && <Badge variant="warning">{t('deadline.closingSoon')}</Badge>}
        {typeMeta && (
          <Badge variant="neutral" className="gap-1 font-normal">
            <Icon name={typeMeta.iconName} size={10} />
            {t(typeMeta.labelKey)}
          </Badge>
        )}
        {/* Triage (match list) has no Apply row — surface application status here. */}
        {isTriage && item.application && (
          <Badge variant="info">
            {STATUS_KEYS[item.application.status]
              ? t(STATUS_KEYS[item.application.status]!)
              : item.application.status}
          </Badge>
        )}
      </div>
      <h3 className="mt-1.5 text-base font-semibold leading-snug tracking-tight text-main">
        <span className="break-words">{title}</span>
      </h3>
      {(company || location) && (
        <p className="mt-0.5 text-sm text-secondary">
          {company}
          {company && location && ' · '}
          {location}
        </p>
      )}
      <DeadlineDate
        // One that ended early must not say "Apply by" a date still to come.
        deadline={ended && !pastDeadline ? undefined : snapshot?.deadline}
        posted_at={snapshot?.posted_at}
        kind={snapshot?.kind}
        variant="full"
        className="mt-1 block text-sm text-secondary"
      />
      {!ended && item.fit_explanation ? (
        <div className="mt-2" data-testid="why-matched">
          <FitExplanationView explanation={item.fit_explanation} compact />
        </div>
      ) : (
        why && (
          <p className="mt-1.5 text-xs leading-relaxed text-brand-ink" data-testid="why-matched">
            {why}
          </p>
        )
      )}
    </>
  );

  const scoreBadge =
    showScore && isMatched && matchPct != null ? (
      <span
        className="shrink-0 rounded-lg bg-brand/10 px-2.5 py-1 text-sm font-semibold tabular-nums text-brand-ink"
        title="Match score (CV + preferences fit)"
      >
        {matchPct}
        {t('card.match')}
      </span>
    ) : null;

  const saveButton = item.starred ? (
    <Button
      type="button"
      variant="secondary"
      size="md"
      onClick={() => onUnstar(item.opportunity_id)}
      aria-label="Remove from saved"
      disabled={isPending}
    >
      ★ {t('cta.saved')}
    </Button>
  ) : ended ? null : (
    <Button
      type="button"
      variant="secondary"
      size="md"
      onClick={() => onStar(item.opportunity_id)}
      aria-label="Save opportunity"
      disabled={isPending}
    >
      ☆ {t('cta.save')}
    </Button>
  );

  const feedbackControls = feedbackOn ? (
    <MatchFeedbackControls
      opportunityId={item.opportunity_id}
      source="shortlist"
      title={title}
      className="mt-3"
    />
  ) : null;

  // "Not for me" replaces Dismiss where feedback is available.
  const dismissButton =
    canDismiss && !feedbackOn ? (
      <Button
        type="button"
        variant="ghost"
        size="md"
        onClick={() => onDismiss!(item.match_id!, item.opportunity_id)}
        aria-label="Dismiss match"
        disabled={isPending}
        title="Hide this match — improves future digests"
      >
        {t('cta.dismiss')}
      </Button>
    ) : null;

  if (hiddenByVote) {
    // Voted "not for me": collapse to one line plus the optional reason, so
    // the shortlist does not jump; Undo (toast) brings the card back.
    return (
      <li className="ds-list-item" data-testid="match-hidden">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <p className="min-w-0 text-sm text-secondary">
            Hidden: <span className="font-semibold text-main">{title}</span>
          </p>
          {/* Undo stays here after the toast is gone. */}
          <button
            ref={undoRef}
            type="button"
            className="btn-ghost btn-sm"
            // Not `disabled` while the vote saves: a disabled button cannot
            // take the focus handed to it above.
            aria-disabled={undoSaving || undefined}
            aria-label={`Undo: show ${title} again`}
            onClick={() => {
              if (undoSaving) return;
              void restoreVote(item.opportunity_id, undoTo ?? undefined, {
                source: 'shortlist',
              }).catch(() => pushToast('Could not undo. Try again.', 'error'));
            }}
          >
            Undo
          </button>
        </div>
        {feedbackControls}
      </li>
    );
  }

  return (
    <li
      className={`ds-list-item flex flex-col gap-3 sm:flex-row sm:items-start sm:gap-4 ${
        isMatched ? 'border-l-[3px] border-l-brand' : ''
      } ${isTriage && listingHref ? 'transition-colors hover:bg-surface-hover/60' : ''}`}
    >
      <div className="min-w-0 flex-1">
        {isTriage && listingHref ? (
          <a
            href={listingHref}
            className="group flex items-start justify-between gap-3 rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus/40 focus-visible:ring-offset-2 focus-visible:ring-offset-page"
            aria-label={`View listing: ${title}`}
          >
            <div className="min-w-0">
              {meta}
              <p className="mt-2 text-xs font-medium text-brand-ink opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
                View listing →
              </p>
            </div>
            {scoreBadge}
          </a>
        ) : (
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">{meta}</div>
            {scoreBadge}
          </div>
        )}

        <div className="mt-3 flex flex-wrap items-stretch gap-2 sm:items-center">
          {isTriage ? (
            <>
              {saveButton}
              {dismissButton}
            </>
          ) : (
            <>
              {item.application ? (
                <Badge variant="info">
                  {STATUS_KEYS[item.application.status]
                    ? t(STATUS_KEYS[item.application.status]!)
                    : item.application.status}
                </Badge>
              ) : ended ? null : (
                <>
                  {active && snapshot?.has_how_to_apply && listingHref ? (
                    <Button as="a" href={listingHref} size="md" className="flex-1 sm:flex-none">
                      {t('card.howToApply')}
                    </Button>
                  ) : (
                    onApply && (
                      <Button
                        type="button"
                        size="md"
                        className="flex-1 sm:flex-none"
                        onClick={() => onApply(item.opportunity_id)}
                        disabled={isPending}
                      >
                        {t('cta.apply')}
                      </Button>
                    )
                  )}
                </>
              )}
              {saveButton}
              {dismissButton}
            </>
          )}
        </div>
        {isTriage && feedbackControls}
      </div>
    </li>
  );
}
