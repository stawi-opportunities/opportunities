import { FREE_TIER } from '@design/brand';

/**
 * Shown when a free user tries to save past the cap (the API answers 402
 * saved_jobs_limit). Calm and specific: what happened and two ways on.
 */
export function SavedLimitNotice({
  onUpgrade,
  onDismiss,
}: {
  onUpgrade?: () => void;
  onDismiss?: () => void;
}) {
  return (
    <div
      className="callout flex flex-col gap-3 sm:flex-row sm:items-center"
      role="status"
      data-testid="saved-limit"
    >
      <p className="flex-1">
        You've saved {FREE_TIER.savedJobsLimit} jobs, the most the free plan keeps. Remove one in
        Saved, or upgrade to save as many as you like.
      </p>
      <div className="flex shrink-0 gap-2">
        {onUpgrade ? (
          <button type="button" className="btn-primary btn-sm" onClick={onUpgrade}>
            See plans
          </button>
        ) : (
          <a className="btn-primary btn-sm" href="/pricing/">
            See plans
          </a>
        )}
        {onDismiss && (
          <button type="button" className="btn-ghost btn-sm" onClick={onDismiss}>
            Not now
          </button>
        )}
      </div>
    </div>
  );
}
