import { useEffect, useState } from 'react';
import { fetchCardAlternative } from '@/api/billing';
import { purchaseATSReport } from '@/api/tools';
import { openPayPage, startCheckoutAndNavigate } from '@/utils/checkout';

export const CARD_ALTERNATIVE_PARAM = 'checkout_alternative';
export const CARD_ALTERNATIVE_PLAN_PARAM = 'checkout_plan';
export const CARD_ALTERNATIVE_REF_PARAM = 'checkout_ref';

type State = { kind: 'idle' } | { kind: 'opening' } | { kind: 'error'; message: string };

// One hand-back per page load: React StrictMode runs effects twice, and a
// second run must not start a second checkout.
let handled = false;

/** Test seam: lets each test handle a fresh hand-back. */
export function resetCardAlternativeHandoff(): void {
  handled = false;
}

/** The hand-back the hosted checkout's "Pay by card in USD" link carries, if any. */
export function readCardAlternative(search: string): { plan?: string; ref?: string } | null {
  const params = new URLSearchParams(search);
  if (params.get(CARD_ALTERNATIVE_PARAM) !== 'card') return null;
  const ref = (params.get(CARD_ALTERNATIVE_REF_PARAM) ?? '').trim();
  const plan = (params.get(CARD_ALTERNATIVE_PLAN_PARAM) ?? '').trim();
  if (ref) return { ref };
  if (plan) return { plan };
  return null;
}

/** Drops the hand-back from the address bar so a reload does not start it again. */
function clearCardAlternativeQuery(): void {
  const u = new URL(window.location.href);
  for (const k of [
    CARD_ALTERNATIVE_PARAM,
    CARD_ALTERNATIVE_PLAN_PARAM,
    CARD_ALTERNATIVE_REF_PARAM,
  ]) {
    u.searchParams.delete(k);
  }
  window.history.replaceState(window.history.state, '', u.pathname + u.search + u.hash);
}

/** What the payer reads when the card checkout could not be opened. */
export function cardAlternativeErrorMessage(err: unknown): string {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = `${code} ${err instanceof Error ? err.message : String(err)}`;
  if (/payment_in_progress/i.test(msg)) {
    return 'A payment request is already waiting for approval on your phone. Approve or decline it there, then try paying by card again.';
  }
  if (/already_paid/i.test(msg)) {
    return 'This checkout is already paid. Nothing more to pay.';
  }
  if (/card_not_offered/i.test(msg)) {
    return 'Paying by card in USD is not offered for this payment. Please use the payment options on the checkout page.';
  }
  if (/already_subscribed|already have an active/i.test(msg)) {
    return 'You already have an active plan.';
  }
  if (/not_found|API_NOT_FOUND|\b404\b/i.test(msg)) {
    return 'We could not find that checkout on your account. Start the payment again from Settings → Subscription.';
  }
  if (/\b401\b|unauthori[sz]ed|sign.?in|not authenticated/i.test(msg)) {
    return 'Please sign in again, then choose "Pay by card" on the checkout page.';
  }
  return 'We could not open the card payment. Please try again from Settings → Subscription.';
}

/**
 * Hosted checkout hand-back: the checkout page's "Pay by card in USD" link
 * returns the payer to /dashboard/?checkout_alternative=card with
 * checkout_plan (a subscription) or checkout_ref (one checkout). This asks
 * billing what to start, opens the card-in-USD checkout for it, and never
 * retries on its own.
 */
export function CardAlternativeHandoff() {
  const [state, setState] = useState<State>({ kind: 'idle' });

  useEffect(() => {
    if (handled) return;
    const q = readCardAlternative(window.location.search);
    if (!q) {
      // A bare or malformed hand-back: drop it so it does not linger.
      if (new URLSearchParams(window.location.search).has(CARD_ALTERNATIVE_PARAM)) {
        clearCardAlternativeQuery();
      }
      return;
    }
    handled = true;
    clearCardAlternativeQuery();
    setState({ kind: 'opening' });
    void (async () => {
      try {
        const alt = await fetchCardAlternative(q);
        if (alt.product === 'plan') {
          await startCheckoutAndNavigate({ plan_id: alt.plan_id, currency: alt.currency || 'USD' });
          return;
        }
        if (alt.product === 'ats_report') {
          const res = await purchaseATSReport(alt.currency || 'USD');
          const payURL = (res.redirect_url || '').trim();
          if (!payURL) throw new Error(res.message || 'Payment page was not ready.');
          openPayPage(payURL);
          return;
        }
        throw new Error('card_not_offered');
      } catch (err) {
        setState({ kind: 'error', message: cardAlternativeErrorMessage(err) });
      }
    })();
  }, []);

  if (state.kind === 'idle') return null;
  if (state.kind === 'opening') {
    return (
      <p className="callout mt-4" role="status" data-testid="card-alternative-status">
        Opening card payment…
      </p>
    );
  }
  return (
    <p className="callout-warn mt-4" role="alert" data-testid="card-alternative-status">
      {state.message}
    </p>
  );
}
