// Free-tier presentation rules for the signed-in, unpaid candidate. The
// limits come from ui/data/free_tier.json (FREE_TIER), which the matching
// API reads too: the server enforces them (it sends only the unlocked
// matches plus locked_count, no fit score or apply URL, and answers 402
// past the saved-jobs cap). These helpers only decide what to draw.
import { FREE_TIER, type FreeTier } from '@design/brand';

export interface TierAccess {
  /** True when the user has an entitled (paid / trial) subscription; a paused plan is free. */
  paid: boolean;
  /** A paused monthly plan (month ended unrenewed): free until it is renewed. */
  paused?: boolean;
  /** A monthly plan on hold while a card dispute is open: free until it is reinstated. */
  suspended?: boolean;
  limits: FreeTier;
}

export function tierAccess(
  status: string | null | undefined,
  limits: FreeTier = FREE_TIER
): TierAccess {
  return {
    paid: status === 'active' || status === 'trial',
    paused: status === 'paused' || status === 'past_due',
    suspended: status === 'suspended',
    limits,
  };
}

/** May this user use the one-tap apply shortcut on a match? */
export function canDirectApply(access: TierAccess): boolean {
  return access.paid || access.limits.directApply;
}

/** May this user see per-job fit scores? */
export function canSeeFitScore(access: TierAccess): boolean {
  return access.paid || access.limits.fitScore;
}

/** Saved-job allowance: null means unlimited. */
export function savedJobsRemaining(savedCount: number, access: TierAccess): number | null {
  if (access.paid) return null;
  return Math.max(0, access.limits.savedJobsLimit - savedCount);
}

/** Plain-language sample-match alert timing for the dashboard. */
export function alertTimingText(access: TierAccess): string {
  if (access.paid) return 'New matches reach you as soon as we find them.';
  const h = access.limits.alertDelayHours;
  if (h <= 0) return 'New matches reach you as soon as we find them.';
  const when = h % 24 === 0 ? `${h / 24} day${h === 24 ? '' : 's'}` : `${h} hours`;
  return `On the free plan, we send at most one sample match every ${when}, ${when} after subscribers get it.`;
}
