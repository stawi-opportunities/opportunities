import { Button } from '@/components/ui/Button';
import { passDate } from '@/utils/pass';

/**
 * The billing panel of a monthly plan on hold while a card dispute
 * (chargeback) on one of its payments is open. There is nothing to pay
 * here: the plan comes back on its own if the dispute is resolved in the
 * payer's favour. The plan keeps renewing on the card meanwhile, so the
 * one action offered is to cancel the renewal.
 */
export function OnHoldPanel({
  renews,
  nextChargeAt,
  onOpenCancel,
}: {
  renews?: boolean;
  nextChargeAt?: string | null;
  onOpenCancel: () => void;
}) {
  return (
    <div
      className="rounded-lg border border-warning/30 bg-warning-soft p-6"
      data-testid="plan-on-hold"
    >
      <p className="text-xs font-semibold uppercase tracking-wide text-warning-ink">Plan on hold</p>
      <h2 className="mt-2 text-xl font-bold text-main">Your plan is on hold</h2>
      <p className="mt-1 text-sm text-main">
        A dispute was opened with your card issuer about one of your payments. While it is open your
        plan is on hold and you see the free shortlist. If the dispute is resolved in your favour,
        your plan comes back by itself. There is nothing to pay here.
      </p>
      {renews ? (
        <>
          <p className="mt-3 text-sm text-secondary">
            Your plan still renews on your card
            {nextChargeAt ? ` on ${passDate(nextChargeAt)}` : ''}. You can stop that at any time.
          </p>
          <div className="mt-4 flex flex-wrap gap-3">
            <Button
              variant="secondary"
              size="sm"
              type="button"
              onClick={onOpenCancel}
              data-testid="on-hold-cancel-renewal"
            >
              Cancel renewal
            </Button>
          </div>
        </>
      ) : (
        <p className="mt-3 text-sm text-secondary">Your plan will not renew.</p>
      )}
    </div>
  );
}
