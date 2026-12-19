import { Button } from '@/components/ui/Button';
import { OFFERED_PLANS, type PlanId } from '@/utils/plans';
import { cardInUsdFrom, priceNote, productPriceFrom, useBillingPlans } from '@/utils/localPrice';

/**
 * The subscriptions a seeker chooses from, side by side (stacked on a
 * phone), each one tap from checkout at the visitor's local price. At most
 * two, from ui/data/plans.json: every place that sells a subscription
 * renders this, so no screen can show a third.
 */
export function PlanOptions({
  busyPlan,
  onSubscribe,
  headingLevel = 2,
}: {
  /** The plan whose checkout is opening; null when none is. */
  busyPlan: PlanId | null;
  onSubscribe: (plan: PlanId, currency?: 'USD') => void;
  headingLevel?: 2 | 4;
}) {
  const prices = useBillingPlans();
  const Heading = headingLevel === 2 ? 'h2' : 'h4';
  return (
    <div className="grid gap-4 sm:grid-cols-2" data-options="subscription">
      {OFFERED_PLANS.map((p, i) => {
        const price = productPriceFrom(prices, p.id);
        // Secondary only: card in USD beside a local (mobile money) default.
        const cardUsd = cardInUsdFrom(prices, p.id);
        const busy = busyPlan === p.id;
        return (
          <section
            key={p.id}
            aria-labelledby={`plan-${p.id}-title`}
            data-plan={p.id}
            className={`flex flex-col gap-3 rounded-2xl p-5 ${
              i === 0
                ? 'border-2 border-brand bg-brand-soft'
                : 'border-[1.5px] border-muted bg-surface'
            }`}
          >
            <div className="flex items-baseline justify-between gap-3">
              <Heading id={`plan-${p.id}-title`} className="text-xl font-bold text-main">
                {p.name}
              </Heading>
              <p className="text-right">
                <span className="text-2xl font-bold text-main" data-testid="plan-price">
                  {price.display}
                </span>
                <span className="block text-xs font-medium text-secondary">a month</span>
              </p>
            </div>
            {/* Its line is kept, so nothing moves when the note arrives. */}
            <p
              className="-mt-3 min-h-[1lh] text-right text-sm text-secondary"
              data-testid="price-note"
            >
              {priceNote(price, true)}
            </p>
            <p className="text-sm text-secondary">{p.tagline}</p>
            <ul className="flex flex-1 flex-col gap-2" aria-label={`${p.name} includes`}>
              {p.features.map((f) => (
                <li key={f} className="flex gap-2 text-sm text-main">
                  <span
                    aria-hidden="true"
                    className="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-brand text-xs font-bold text-brand-on"
                  >
                    ✓
                  </span>
                  <span className="min-w-0 break-words">{f}</span>
                </li>
              ))}
            </ul>
            {p.purchaseNote && (
              <p className="text-sm text-secondary" data-testid="purchase-note">
                {p.purchaseNote}
              </p>
            )}
            <Button
              variant={i === 0 ? 'primary' : 'secondary'}
              size="lg"
              block
              onClick={() => onSubscribe(p.id)}
              disabled={busyPlan !== null}
              loading={busy}
              data-testid={`subscribe-${p.id}`}
              aria-label={busy ? undefined : `Subscribe to ${p.name}: ${price.display} a month`}
            >
              {busy ? 'Opening checkout…' : `Choose ${p.name}`}
            </Button>
            {cardUsd && (
              <p className="text-center text-sm text-secondary">
                <button
                  type="button"
                  className="link"
                  onClick={() => onSubscribe(p.id, 'USD')}
                  disabled={busyPlan !== null}
                  data-testid={`subscribe-${p.id}-card-usd`}
                >
                  Pay by card (USD)
                </button>{' '}
                {cardUsd}/month
              </p>
            )}
          </section>
        );
      })}
    </div>
  );
}
