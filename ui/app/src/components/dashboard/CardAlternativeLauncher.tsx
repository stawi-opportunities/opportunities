import { useEffect, useRef, useState } from 'react';
import { fetchCardAlternative } from '@/api/billing';
import { purchaseATSReport } from '@/api/tools';
import { openPayPage, startCheckoutAndNavigate } from '@/utils/checkout';
import type { PlanId } from '@/utils/plans';

/** Query the hosted checkout (or our own card link on it) returns with. */
export const CARD_ALTERNATIVE_PARAM = 'checkout_alternative';
export const CARD_ALTERNATIVE_REF_PARAM = 'checkout_ref';
export const CARD_ALTERNATIVE_PLAN_PARAM = 'checkout_plan';

/** Checkout-return params the card switch replaces (so nothing else polls them). */
const RETURN_PARAMS = [
  CARD_ALTERNATIVE_PARAM,
  CARD_ALTERNATIVE_REF_PARAM,
  CARD_ALTERNATIVE_PLAN_PARAM,
  'billing',
  'prompt_id',
  'session',
];

/** True when the dashboard URL asks to pay a pending checkout by card instead. */
export function isCardAlternativeReturn(search = window.location.search): boolean {
  try {
    return new URLSearchParams(search).get(CARD_ALTERNATIVE_PARAM) === 'card';
  } catch {
    return false;
  }
}

type State = { kind: 'idle' } | { kind: 'starting' } | { kind: 'error'; message: string };

/**
 * "Pay by card" from the hosted checkout: the payer's local-currency
 * checkout (KES, GHS, UGX by mobile money) is paid by card in USD instead.
 * The ref is resolved by the server among the payer's own pending checkouts
 * only; then the same USD checkout the pricing pages offer is started and
 * the payer goes straight to the card page.
 */
export function CardAlternativeLauncher() {
  const [state, setState] = useState<State>({ kind: 'idle' });
  const started = useRef(false);

  useEffect(() => {
    if (started.current || !isCardAlternativeReturn()) return;
    started.current = true;
    const params = new URLSearchParams(window.location.search);
    const ref = params.get(CARD_ALTERNATIVE_REF_PARAM) ?? '';
    const plan = params.get(CARD_ALTERNATIVE_PLAN_PARAM) ?? '';
    const u = new URL(window.location.href);
    RETURN_PARAMS.forEach((p) => u.searchParams.delete(p));
    window.history.replaceState(null, '', u.pathname + (u.search || '') + u.hash);
    if (!ref && !plan) return;

    setState({ kind: 'starting' });
    void (async () => {
      try {
        const alt = await fetchCardAlternative(ref ? { ref } : { plan });
        if (alt.product === 'ats_report') {
          const res = await purchaseATSReport(alt.currency);
          if (!res.redirect_url) throw new Error('The card payment page did not open.');
          openPayPage(res.redirect_url);
          return;
        }
        await startCheckoutAndNavigate({ plan_id: alt.plan_id as PlanId, currency: alt.currency });
      } catch (e) {
        const msg = e instanceof Error ? e.message : String(e);
        setState({
          kind: 'error',
          message: /already_paid/.test(msg)
            ? 'This payment is already complete.'
            : /card_not_offered/.test(msg)
              ? 'Card payment is not available for this purchase. Pay with mobile money instead.'
              : 'We could not open the card payment. Choose “Pay by card in USD” on your plan.',
        });
      }
    })();
  }, []);

  if (state.kind === 'starting') {
    return (
      <p className="callout mt-4" role="status" data-testid="card-alternative-status">
        Opening card payment in USD…
      </p>
    );
  }
  if (state.kind === 'error') {
    return (
      <p className="callout-warn mt-4" role="alert" data-testid="card-alternative-status">
        {state.message}
      </p>
    );
  }
  return null;
}
