import { useCallback, useEffect, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import { startLoginReturningTo } from '@/auth/startLogin';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { checkoutRefusal } from '@/utils/checkoutRefusal';
import { normalizePlan, type PlanId } from '@/utils/plans';

const PLAN_PARAM = 'plan';
const CHECKOUT_PARAM = 'checkout';

/** Pricing URL meaning "after sign-in, go straight to checkout". */
export function pricingCheckoutReturnTo(plan: string): string {
  return `/pricing/?${PLAN_PARAM}=${encodeURIComponent(plan)}&${CHECKOUT_PARAM}=1`;
}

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

  const beginCheckout = useCallback(async (plan: PlanId) => {
    setError('');
    try {
      await startCheckoutAndNavigate({ plan_id: plan });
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

  // Back from sign-in with a subscribe intent: open checkout at once.
  useEffect(() => {
    if (!hasSession || started.current) return;
    const params = new URLSearchParams(window.location.search);
    const plan = normalizePlan(params.get(PLAN_PARAM));
    if (params.get(CHECKOUT_PARAM) !== '1' || !plan) return;
    started.current = true;
    // Drop the intent so a reload or a back navigation cannot charge twice.
    window.history.replaceState(window.history.state, '', window.location.pathname);
    void beginCheckout(plan);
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
        void startLoginReturningTo(login, pricingCheckoutReturnTo(plan)).then((res) => {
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
