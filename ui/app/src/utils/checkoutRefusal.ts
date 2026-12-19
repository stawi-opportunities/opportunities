import { PriceChangedError } from '@/utils/priceChanged';

/**
 * A checkout refused for a payment already under way: a request waiting on
 * the phone, or one that is paid and being confirmed. The payer may have been
 * charged, so this never says otherwise.
 */
export const PAYMENT_IN_PROGRESS =
  'A payment is already in progress. If a request is waiting for approval on your phone, ' +
  'approve or decline it there, then try again. If you have paid, your plan starts in a moment.';

export const PLAN_PAUSED =
  'Your plan is paused. Renew it to get it back, or to choose another plan, cancel it first ' +
  'in Settings → Subscription.';

/**
 * After a failure that does not say whether a payment started (no answer, a
 * gateway error): the payer may have been asked to pay, so say where to look.
 */
export const CHECK_BEFORE_RETRY = 'Check your phone or your dashboard before trying again.';

/** What the payer reads when a checkout did not open for a known reason; null for any other failure. */
export function checkoutRefusal(e: unknown): string | null {
  if (e instanceof PriceChangedError) return e.message;
  const code = e && typeof e === 'object' && 'code' in e ? String(e.code) : '';
  const msg = `${code} ${e instanceof Error ? e.message : String(e)}`;
  if (/payment_in_progress/i.test(msg)) return PAYMENT_IN_PROGRESS;
  if (/plan_paused/i.test(msg)) return PLAN_PAUSED;
  return null;
}
