import { UsdCardLink } from '@/components/billing/UsdCardLink';
import { usePlanPrice } from '@/utils/localPrice';
import { useState } from 'react';
import { Button } from '@/components/ui/Button';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { OFFERED_PLANS, planById, type PlanId } from '@/utils/plans';

export function CompletePaymentPanel({
  plan: serverPlan,
  status,
}: {
  plan: PlanId | null;
  status: string;
}) {
  // A pending signup for a plan that is no longer offered (e.g. an abandoned Managed checkout) is
  // finished on Starter; a past_due subscriber keeps their plan.
  const plan: PlanId | null =
    serverPlan && status !== 'past_due' && !OFFERED_PLANS.some((p) => p.id === serverPlan)
      ? 'starter'
      : serverPlan;
  const headline =
    status === 'past_due'
      ? "Your last payment didn't go through"
      : status === 'cancelled'
        ? 'Your subscription is cancelled'
        : plan
          ? `Finish setting up your ${planById(plan).name} plan`
          : 'Subscribe to unlock matching';
  const body =
    status === 'past_due'
      ? 'Update your payment details to resume matching.'
      : status === 'cancelled'
        ? 'Re-activate any time to start receiving matches again.'
        : plan
          ? 'Complete checkout to unlock matches, digests, and your plan caps.'
          : 'Choose a plan to get AI matches and digests. Matching requires an active subscription.';
  return (
    <div className="rounded-lg border border-amber-300 bg-amber-50 p-6 dark:border-amber-700 dark:bg-amber-900/20">
      <p className="text-xs font-semibold uppercase tracking-wide text-amber-700 dark:text-amber-300">
        Action needed
      </p>
      <h2 className="mt-2 text-xl font-bold text-gray-900 dark:text-white">{headline}</h2>
      <p className="mt-1 text-sm text-gray-700 dark:text-gray-300">{body}</p>
      <div className="mt-4 flex flex-wrap gap-3">
        {plan && status !== 'cancelled' ? (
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
  const { label } = usePlanPrice(plan);

  const go = async () => {
    setBusy(true);
    setErr(null);
    try {
      await startCheckoutAndNavigate({ plan_id: plan });
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Checkout failed. Please try again.');
      setBusy(false);
    }
  };

  return (
    <div>
      <Button variant="primary" size="sm" type="button" onClick={() => void go()} disabled={busy}>
        {busy ? 'Opening payment…' : `Pay ${label}/mo`}
      </Button>
      <UsdCardLink plan={plan} disabled={busy} />
      {err && <p className="mt-2 text-xs text-red-700 dark:text-red-400">{err}</p>}
    </div>
  );
}
