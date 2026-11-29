// Free tier shortlist: an unpaid user sees the first N matches in full and
// the rest as locked rows with an upgrade prompt. Owner decision; N comes from
// site-params freeShortlistSize (hugo.toml), the switch from freeTierDashboard.

import { getConfig } from '@/utils/config';
import { isPaidSubscriptionStatus } from '@/utils/userStage';

/** Number of matches an unpaid user may see, or Infinity when nothing is locked. */
export function matchAllowance(subscriptionStatus: string | null | undefined): number {
  if (isPaidSubscriptionStatus(subscriptionStatus)) return Infinity;
  const cfg = getConfig();
  if (!cfg.freeTierDashboard) return Infinity; // hard paywall: unpaid users never get here
  return cfg.freeShortlistSize;
}

/**
 * Split feed rows into what is shown and how many matches are locked.
 * Only scored matches count against the allowance; saved/applied rows the
 * user created themselves always show. Order is preserved.
 */
export function splitShortlist<T extends { score?: number }>(
  items: T[],
  allowance: number
): { visible: T[]; locked: number } {
  if (!Number.isFinite(allowance)) return { visible: items, locked: 0 };
  const visible: T[] = [];
  let matches = 0;
  let locked = 0;
  for (const it of items) {
    if ((it.score ?? 0) > 0) {
      matches++;
      if (matches > allowance) {
        locked++;
        continue;
      }
    }
    visible.push(it);
  }
  return { visible, locked };
}
