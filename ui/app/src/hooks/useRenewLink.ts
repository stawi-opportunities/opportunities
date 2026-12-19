import { useEffect, useRef, useState } from 'react';
import type { MeSubscription } from '@/api/profile';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { CHECK_BEFORE_RETRY, checkoutRefusal } from '@/utils/checkoutRefusal';
import { offeredPlan, type PlanId } from '@/utils/plans';
import { isSubscription, renewalOpen, renewPlanFrom, withoutRenew } from '@/utils/pass';
import { isPaidSubscriptionStatus, isPausedSubscriptionStatus } from '@/utils/userStage';

export type RenewState =
  | { kind: 'idle' }
  | { kind: 'starting'; plan: PlanId }
  | { kind: 'too_early'; plan: PlanId }
  /** A monthly subscriber: the plan renews itself, so no second checkout. */
  | { kind: 'subscribed'; plan: PlanId }
  /** A paused monthly plan: it is renewed ("Renew"), never bought again. */
  | { kind: 'paused'; plan: PlanId }
  | { kind: 'error'; plan: PlanId; message: string };

/**
 * Handles the renew link from pass emails (/dashboard/?renew=<plan>#billing):
 * once the subscription is known, opens checkout for that plan, or explains
 * that the next month can only be bought in the last week of a pass. A
 * monthly subscriber who is still entitled is never sent to a second
 * checkout: their plan renews on its own, and a paused one is renewed from
 * the billing panel instead. The param is removed first, so it
 * acts once. `renew(plan)` is the same action for the "Buy next month" button.
 */
export function useRenewLink(sub: MeSubscription | undefined): {
  state: RenewState;
  renew: (plan: PlanId) => Promise<void>;
  dismiss: () => void;
} {
  const [state, setState] = useState<RenewState>({ kind: 'idle' });
  const done = useRef(false);

  const renew = async (requested: PlanId, priceShown = true) => {
    const plan = offeredPlan(requested);
    setState({ kind: 'starting', plan });
    try {
      await startCheckoutAndNavigate({ plan_id: plan }, { priceShown });
    } catch (e) {
      const msg = e instanceof Error ? e.message : '';
      if (/already_subscribed/i.test(msg)) {
        setState({ kind: 'too_early', plan });
        return;
      }
      if (/plan_paused/i.test(msg)) {
        setState({ kind: 'paused', plan });
        return;
      }
      setState({
        kind: 'error',
        plan,
        message: checkoutRefusal(e) ?? `We couldn't open checkout. ${CHECK_BEFORE_RETRY}`,
      });
    }
  };

  useEffect(() => {
    if (done.current || !sub || typeof window === 'undefined') return;
    const plan = renewPlanFrom(window.location.search);
    if (!plan) return;
    done.current = true;
    window.history.replaceState(window.history.state, '', withoutRenew(window.location.href));
    const entitled = isPaidSubscriptionStatus(sub.status);
    if (isPausedSubscriptionStatus(sub.status) && isSubscription(sub)) {
      setState({ kind: 'paused', plan });
      return;
    }
    if (entitled && isSubscription(sub)) {
      setState({ kind: 'subscribed', plan });
      return;
    }
    if (entitled && !renewalOpen(sub.access_until)) {
      setState({ kind: 'too_early', plan });
      return;
    }
    // The email may be days old: the pay page shows today's amount first.
    void renew(plan, false);
  }, [sub]);

  return { state, renew: (plan) => renew(plan), dismiss: () => setState({ kind: 'idle' }) };
}
