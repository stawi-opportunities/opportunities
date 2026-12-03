// Paid plans are monthly subscriptions that renew until cancelled. Older
// one-month passes (kind "pass") do not renew: their next month can be
// bought in the last week of a pass (it starts when the current one ends);
// the backend enforces the same window (pkg/billing RenewalOpensBefore).
import type { MeSubscription } from '@/api/profile';
import { normalizePlan, offeredPlan, type PlanId } from '@/utils/plans';

/** True for a monthly billing subscription (it renews itself; never sell it a second month). */
export function isSubscription(sub: Pick<MeSubscription, 'kind'> | undefined | null): boolean {
  return sub?.kind === 'subscription';
}

export const RENEWAL_OPENS_DAYS = 7;
const DAY = 24 * 60 * 60 * 1000;

/** True when the next month can be bought now: no end known, ended, or within 7 days. */
export function renewalOpen(accessUntil: string | undefined | null, now = Date.now()): boolean {
  if (!accessUntil) return true;
  const end = Date.parse(accessUntil);
  if (Number.isNaN(end)) return true;
  return end - now <= RENEWAL_OPENS_DAYS * DAY;
}

/** "29 December 2026", or '' when there is no usable date. */
export function passDate(accessUntil: string | undefined | null): string {
  if (!accessUntil) return '';
  const d = new Date(accessUntil);
  return Number.isNaN(d.getTime())
    ? ''
    : // Paid periods end on a UTC date: show that date wherever the reader is.
      d.toLocaleDateString(undefined, {
        year: 'numeric',
        month: 'long',
        day: 'numeric',
        timeZone: 'UTC',
      });
}

/** The plan in a renew link (/dashboard/?renew=<plan>#billing), or null. */
export function renewPlanFrom(search: string): PlanId | null {
  const plan = normalizePlan(new URLSearchParams(search).get('renew'));
  // Only offered plans are sold: a renew link for a retired plan buys Starter.
  return plan ? offeredPlan(plan) : null;
}

/** The same URL without ?renew=, so Back or a reload never starts checkout again. */
export function withoutRenew(href: string): string {
  const url = new URL(href);
  url.searchParams.delete('renew');
  return url.pathname + url.search + url.hash;
}
