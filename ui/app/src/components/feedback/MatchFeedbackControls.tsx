import { useId, useState } from 'react';
import clsx from 'clsx';
import {
  FeedbackUnavailableError,
  NOT_FOR_ME_REASONS,
  REASON_TEXT_MAX,
  type MatchVote,
  type NotForMeReason,
} from '@/api/matchFeedback';
import { useMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToast } from '@/hooks/useToast';
import { countryName } from '@/utils/countryName';

export interface MatchFeedbackControlsProps {
  opportunityId: string;
  /** Where the vote is cast (recorded for metrics). */
  source: 'shortlist' | 'listing';
  /** Listing title, for accessible names ("Not for me: Accountant"). */
  title?: string;
  /** Called after a not-for-me vote is saved (the shortlist hides the card). */
  onHidden?: (opportunityId: string) => void;
  /** Called when undo brings a hidden listing back. */
  onRestored?: (opportunityId: string) => void;
  className?: string;
}

const HIDDEN_MESSAGE = {
  shortlist: 'Hidden from your shortlist and emails.',
  listing: 'We won’t show this one in your shortlist or emails.',
} as const;

/**
 * "Good match" / "Not for me" on a match. One tap records the vote; after
 * "Not for me" the seeker may add one reason chip ("Other" takes a few
 * words). Every change offers Undo in a toast. Renders nothing until the
 * feedback endpoint is known to exist (the parent loads it through the
 * match feedback store), so the UI degrades to today's cards while the
 * backend is not deployed.
 */
export function MatchFeedbackControls({
  opportunityId,
  source,
  title,
  onHidden,
  onRestored,
  className,
}: MatchFeedbackControlsProps) {
  const available = useMatchFeedbackStore((s) => s.available);
  const current = useMatchFeedbackStore((s) => s.votes[opportunityId]);
  const vote = useMatchFeedbackStore((s) => s.vote);
  const restore = useMatchFeedbackStore((s) => s.restore);
  const { push: toast } = useToast();
  // Shared per listing, so a remounted copy (the card collapsing after
  // "Not for me") cannot send a second change while the first is saving.
  const busy = useMatchFeedbackStore((s) => s.saving[opportunityId] === true);
  const [otherOpen, setOtherOpen] = useState(false);
  const [otherText, setOtherText] = useState('');
  const [nudge, setNudge] = useState<string | null>(null);
  const groupLabelId = useId();
  const reasonLabelId = useId();
  const otherInputId = useId();

  if (available !== true) return null;

  const label = (s: string) => (title ? `${s}: ${title}` : s);

  /** Records the vote; resolves true once it is saved. */
  async function cast(
    next: MatchVote,
    reason?: NotForMeReason,
    reasonText?: string
  ): Promise<boolean> {
    if (useMatchFeedbackStore.getState().saving[opportunityId]) return false;
    // Pressing the vote already cast changes nothing.
    if (!reason && current?.vote === next) return false;
    try {
      const { result, previous } = await vote(opportunityId, next, {
        source,
        reason,
        reason_text: reasonText,
      });
      setNudge(
        result.avoid_changed && result.avoid_countries.length > 0
          ? `We’ll show fewer on-site roles in ${result.avoid_countries.map(countryName).join(', ')}.`
          : null
      );
      const wasHidden = previous?.vote === 'not_for_me';
      if (next === 'not_for_me' && !wasHidden) onHidden?.(opportunityId);
      // Picking a reason refines the same vote: no new undo toast.
      if (reason && wasHidden) return true;
      toast(
        next === 'good' ? 'Thanks — noted. It helps us tune your matches.' : HIDDEN_MESSAGE[source],
        'success',
        {
          action: {
            label: 'Undo',
            onAction: () => {
              setOtherOpen(false);
              void restore(opportunityId, previous, { source })
                .then(() => {
                  setNudge(null);
                  if (next === 'not_for_me' && !wasHidden) onRestored?.(opportunityId);
                })
                .catch(() => toast('Could not undo. Try again.', 'error'));
            },
          },
        }
      );
      return true;
    } catch (err) {
      if (err instanceof FeedbackUnavailableError) {
        useMatchFeedbackStore.setState({ available: false });
        return false;
      }
      toast('Could not save your feedback. Try again.', 'error');
      return false;
    }
  }

  const isGood = current?.vote === 'good';
  const isNotForMe = current?.vote === 'not_for_me';

  return (
    <div className={clsx('flex flex-col gap-3', className)} data-testid="match-feedback">
      <div
        role="group"
        aria-labelledby={groupLabelId}
        className="flex flex-wrap items-center gap-2"
      >
        <span id={groupLabelId} className="sr-only">
          {label('Rate this match')}
        </span>
        <button
          type="button"
          className="chip min-h-[44px]"
          aria-pressed={isGood}
          aria-label={label('Good match')}
          disabled={busy}
          onClick={() => void cast('good')}
        >
          <span aria-hidden="true">👍</span> Good match
        </button>
        <button
          type="button"
          className="chip min-h-[44px]"
          aria-pressed={isNotForMe}
          aria-label={label('Not for me')}
          disabled={busy}
          onClick={() => void cast('not_for_me')}
        >
          Not for me
        </button>
      </div>

      {isNotForMe && (
        <div className="flex flex-col gap-2" data-testid="not-for-me-reasons">
          <p id={reasonLabelId} className="text-sm text-secondary">
            What was off? <span className="text-xs">(optional)</span>
          </p>
          <div role="group" aria-labelledby={reasonLabelId} className="flex flex-wrap gap-2">
            {NOT_FOR_ME_REASONS.map((r) => {
              const pressed =
                r.id === 'other'
                  ? otherOpen || current?.reason === 'other'
                  : current?.reason === r.id;
              return (
                <button
                  key={r.id}
                  type="button"
                  className="chip min-h-[44px]"
                  aria-pressed={pressed}
                  disabled={busy}
                  onClick={() => {
                    if (r.id === 'other') {
                      setOtherOpen(true);
                      return;
                    }
                    setOtherOpen(false);
                    void cast('not_for_me', r.id);
                  }}
                >
                  {r.label}
                </button>
              );
            })}
          </div>
          {otherOpen && (
            <form
              className="flex flex-col gap-2 sm:flex-row sm:items-center"
              onSubmit={(e) => {
                e.preventDefault();
                void cast('not_for_me', 'other', otherText.trim()).then((ok) => {
                  if (ok) setOtherOpen(false);
                });
              }}
            >
              <label htmlFor={otherInputId} className="sr-only">
                Tell us what was off (optional)
              </label>
              <input
                id={otherInputId}
                type="text"
                maxLength={REASON_TEXT_MAX}
                value={otherText}
                onChange={(e) => setOtherText(e.target.value)}
                placeholder="A few words (optional)"
                className="min-h-[44px] w-full rounded-lg border border-muted bg-surface px-3 text-sm text-main sm:flex-1"
                autoComplete="off"
              />
              <button type="submit" className="btn-secondary btn-sm" disabled={busy}>
                Save
              </button>
            </form>
          )}
        </div>
      )}

      {nudge && (
        <p role="status" className="text-sm text-brand-ink">
          {nudge}
        </p>
      )}
    </div>
  );
}
