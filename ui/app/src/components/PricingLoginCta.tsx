import { useCallback, useEffect, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import { startLoginReturningTo } from '@/auth/startLogin';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { loadBillingPlans } from '@/utils/localPrice';
import { shownCharge } from '@/utils/priceChanged';
import { checkoutRefusal } from '@/utils/checkoutRefusal';
import { normalizePlan, type PlanId } from '@/utils/plans';

const PLAN_PARAM = 'plan';
const CHECKOUT_PARAM = 'checkout';
const CURRENCY_PARAM = 'currency';
const RATE_PARAM = 'rate';

/** The price a buyer tapped on, kept through the sign-in: its currency and rate. */
type Shown = { currency?: string; rate_id?: string };

/** Pricing URL meaning "after sign-in, go straight to checkout" at the price shown before it. */
export function pricingCheckoutReturnTo(plan: string, shown: Shown = {}): string {
  const q = new URLSearchParams({ [PLAN_PARAM]: plan, [CHECKOUT_PARAM]: '1' });
  if (shown.currency && shown.rate_id) {
    q.set(CURRENCY_PARAM, shown.currency);
    q.set(RATE_PARAM, shown.rate_id);
  }
  return `/pricing/?${q}`;
}

/** Sign-in never waits long for the price: without it the pay page shows the amount first. */
const soon = () => new Promise<Shown>((done) => setTimeout(() => done({}), 1500));

/**
 * Pricing plan buttons: subscribing is one step.
 *
 * - Signed in: open hosted checkout at once (the plan link's onboarding
 *   fallback stays only for no-JS).
 * - Signed out: sign in returning to the pricing page with the subscribe
 *   intent, which this island then turns into checkout immediately.
 *
 * A payer without a profile/contact cannot check out: they are sent to
 * onboarding for that plan instead, so the flow still completes.
 */
export default function PricingLoginCta() {
  const { hasSession, login } = useAuth();
  const [error, setError] = useState('');
  const started = useRef(false);

  const beginCheckout = useCallback(async (plan: PlanId, shown?: Shown) => {
    setError('');
    try {
      await startCheckoutAndNavigate(
        { plan_id: plan, ...shown },
        // Back from sign-in without the price tapped on: the pay page shows it.
        { priceShown: !shown || Boolean(shown.rate_id) }
      );
    } catch (e) {
      const refusal = checkoutRefusal(e);
      if (refusal) return setError(refusal);
      const msg = e instanceof Error ? e.message : String(e);
      if (/profile|contact|not found|404/i.test(msg)) {
        window.location.assign(`/onboarding/?plan=${encodeURIComponent(plan)}`);
        return;
      }
      setError(msg || 'Checkout is unavailable right now. Please try again.');
    }
  }, []);

  // Read at page load, so a tap is charged the price the cards show.
  useEffect(() => {
    void loadBillingPlans();
  }, [hasSession]);

  // Back from sign-in with a subscribe intent: open checkout at once.
  useEffect(() => {
    if (!hasSession || started.current) return;
    const params = new URLSearchParams(window.location.search);
    const plan = normalizePlan(params.get(PLAN_PARAM));
    if (params.get(CHECKOUT_PARAM) !== '1' || !plan) return;
    started.current = true;
    // Drop the intent so a reload or a back navigation cannot charge twice.
    window.history.replaceState(window.history.state, '', window.location.pathname);
    const currency = params.get(CURRENCY_PARAM) ?? '';
    const rate = params.get(RATE_PARAM) ?? '';
    void beginCheckout(plan, currency && rate ? { currency, rate_id: rate } : {});
  }, [hasSession, beginCheckout]);

  useEffect(() => {
    const links = document.querySelectorAll<HTMLAnchorElement>('a[data-login-cta]');
    if (!links.length) return;

    const handlers: Array<{ el: HTMLAnchorElement; fn: (e: MouseEvent) => void }> = [];
    links.forEach((el) => {
      const fn = (e: MouseEvent) => {
        const plan = normalizePlan(el.getAttribute('data-plan'));
        if (!plan) return; // keep the href fallback
        e.preventDefault();
        if (hasSession) {
          void beginCheckout(plan);
          return;
        }
        setError('');
        void Promise.race([shownCharge(plan), soon()])
          .then((shown) => startLoginReturningTo(login, pricingCheckoutReturnTo(plan, shown)))
          .then((res) => {
            if (!res.ok && res.message) setError(res.message);
          });
      };
      el.addEventListener('click', fn);
      handlers.push({ el, fn });
    });

    return () => handlers.forEach(({ el, fn }) => el.removeEventListener('click', fn));
  }, [hasSession, login, beginCheckout]);

  if (!error) return null;
  return (
    <p className="mx-auto mt-4 max-w-md text-center text-sm text-danger-ink" role="alert">
      {error}
    </p>
  );
}
