import { useState } from 'react';
import { Button } from '@/components/ui/Button';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { OFFERED_PLANS, planById, type PlanId } from '@/utils/plans';
import { useProductPrice } from '@/utils/localPrice';
import { UsdCardOption } from '@/components/billing/UsdCardOption';
import { isPausedSubscriptionStatus } from '@/utils/userStage';
import { PausedRenewAction } from '@/components/dashboard/PausedRenewAction';

export function CompletePaymentPanel({
  plan: serverPlan,
  status,
}: {
  plan: PlanId | null;
  status: string;
}) {
  // A pending signup for a plan that is no longer offered (e.g. an abandoned Managed checkout) is
  // finished on Starter; a paused subscriber keeps their plan.
  const paused = isPausedSubscriptionStatus(status);
  const plan: PlanId | null =
    serverPlan && !paused && !OFFERED_PLANS.some((p) => p.id === serverPlan)
      ? 'starter'
      : serverPlan;
  // A free user is not in trouble: offer the plans calmly.
  if (!plan && (status === 'none' || !status)) return <FreePlanPanel />;
  const headline = paused
    ? 'Your plan is paused'
    : status === 'cancelled'
      ? 'Your subscription is cancelled'
      : plan
        ? `Finish setting up your ${planById(plan).name} plan`
        : 'Subscribe to unlock matching';
  const body = paused
    ? 'This month was not renewed. Renew to continue: your plan is back the moment you pay.'
    : status === 'cancelled'
      ? 'Re-activate any time to start receiving matches again.'
      : plan
        ? 'Complete checkout to unlock matches, digests, and your plan caps.'
        : 'Choose a plan to get AI matches and digests. Matching requires an active subscription.';
  return (
    <div className="rounded-lg border border-warning/30 bg-warning-soft p-6">
      <p className="text-xs font-semibold uppercase tracking-wide text-warning-ink">
        Action needed
      </p>
      <h2 className="mt-2 text-xl font-bold text-main">{headline}</h2>
      <p className="mt-1 text-sm text-main">{body}</p>
      <div className="mt-4 flex flex-wrap gap-3">
        {paused ? (
          <PausedRenewAction />
        ) : plan && status !== 'cancelled' ? (
          <RetryCheckoutButton plan={plan} />
        ) : (
          <Button variant="primary" size="sm" onClick={() => (window.location.href = '/pricing/')}>
            Choose a plan
          </Button>
        )}
        <Button
          variant="secondary"
          size="sm"
          onClick={() => (window.location.href = '/onboarding/')}
        >
          Edit preferences
        </Button>
      </div>
    </div>
  );
}

function RetryCheckoutButton({ plan }: { plan: PlanId }) {
  const [err, setErr] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const price = useProductPrice(plan);

  const go = async (currency?: string) => {
    setBusy(true);
    setErr(null);
    try {
      await startCheckoutAndNavigate({ plan_id: plan, currency });
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Checkout failed. Please try again.');
      setBusy(false);
    }
  };

  return (
    <div>
      <Button
        variant="primary"
        size="sm"
        type="button"
        onClick={() => void go(price.currency || undefined)}
        disabled={busy}
      >
        {busy ? 'Opening payment…' : `Pay ${price.display}/mo`}
      </Button>
      <UsdCardOption
        usd={price.usdCard}
        disabled={busy}
        onClick={() => void go('USD')}
        className="mt-2 block"
      />
      {err && <p className="mt-2 text-xs text-danger-ink">{err}</p>}
    </div>
  );
}

/** Settings → Subscription for someone on the free shortlist. */
function FreePlanPanel() {
  return (
    <div className="well" data-testid="free-plan-panel">
      <h2 className="text-xl font-bold">You're on the free plan</h2>
      <p className="mt-1 text-sm text-secondary">
        You see your top matches in full. A plan shows every match the morning it appears, with
        one-tap apply and fit scores.
      </p>
      <div className="mt-4 flex flex-wrap gap-3">
        <a className="btn-primary btn-sm" href="/onboarding/?plan=starter">
          Choose a plan
        </a>
        <a className="btn-secondary btn-sm" href="/pricing/">
          Compare plans
        </a>
      </div>
    </div>
  );
}
