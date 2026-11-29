import { useState } from 'react';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { formatPrice, usePlanPrice } from '@/utils/localPrice';
import type { PlanId } from '@/utils/plans';

/**
 * "Pay by card in USD instead" for payers whose local price has no card
 * option (Kenya, Ghana, Uganda: mobile money and bank transfer only). Renders
 * nothing where the local price is already payable by card.
 */
export function UsdCardLink({ plan, disabled }: { plan: PlanId; disabled?: boolean }) {
  const { usdCard } = usePlanPrice(plan);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  if (!usdCard) return null;

  const go = async () => {
    setBusy(true);
    setErr(null);
    try {
      await startCheckoutAndNavigate({ plan_id: plan, currency: 'USD' });
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Checkout failed. Please try again.');
      setBusy(false);
    }
  };

  return (
    <p className="mt-2 text-xs text-gray-600 dark:text-stone-300">
      <button
        type="button"
        data-testid="pay-usd-card"
        onClick={() => void go()}
        disabled={disabled || busy}
        className="underline underline-offset-2 hover:text-gray-900 disabled:opacity-60 dark:hover:text-white"
      >
        {busy ? 'Opening card payment…' : `Pay by card in USD instead (${formatPrice(usdCard)})`}
      </button>
      {err && <span className="ml-2 text-red-700 dark:text-red-400">{err}</span>}
    </p>
  );
}
