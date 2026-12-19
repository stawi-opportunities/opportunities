import { useState } from 'react';
import { Button } from '@/components/ui/Button';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { OFFERED_PLANS } from '@/utils/plans';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import { cardInUsdFrom, productPriceFrom, useBillingPlans } from '@/utils/localPrice';
import type { TierAccess } from '@/utils/freeTier';
import { PausedRenewAction } from '@/components/dashboard/PausedRenewAction';
import { useI18n } from '@/i18n/I18nProvider';

/**
 * The subscription step after onboarding: a free seeker has seen their top
 * matches; to keep using Stawi CV fully they subscribe. Price and plan come
 * from the plan catalog (utils/plans.ts mirrors pkg/billing.Catalog), priced
 * for the visitor's country by GET /billing/plans; checkout is the existing
 * hosted checkout (startCheckoutAndNavigate).
 * Paid seekers never see it; a paused plan is offered its renewal instead.
 */
export function SubscribePrompt({
  tier,
  welcome = false,
  onComparePlans,
  searchFirst = false,
}: {
  tier: TierAccess;
  /** On the search-first free dashboard (no free shortlist shown). */
  searchFirst?: boolean;
  /** Just finished onboarding: these were their first matches. */
  welcome?: boolean;
  onComparePlans?: () => void;
}) {
  const plan = OFFERED_PLANS[0];
  const plans = useBillingPlans();
  const price = productPriceFrom(plans, plan?.id ?? 'starter');
  // Secondary only: card in USD beside a local (mobile money) default.
  const cardUsd = cardInUsdFrom(plans, plan?.id ?? 'starter');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (tier.paid || !plan) return null;
  if (tier.paused) return <PausedPrompt />;

  async function subscribe(currency?: 'USD') {
    if (!plan || busy) return;
    setBusy(true);
    setError(null);
    try {
      await startCheckoutAndNavigate(
        currency ? { plan_id: plan.id, currency } : { plan_id: plan.id }
      );
    } catch (e) {
      setError(
        `We couldn't open checkout (${e instanceof Error && e.message ? e.message : 'network error'}). You have not been charged.`
      );
      setBusy(false);
    }
  }

  return (
    <section
      aria-labelledby="subscribe-prompt-h"
      data-testid="subscribe-prompt"
      className={`rounded-xl border-[1.5px] px-4 py-5 sm:px-6 ${
        welcome ? 'border-brand bg-brand-soft' : 'border-muted bg-surface'
      }`}
    >
      <h3 id="subscribe-prompt-h" className="text-xl font-bold text-main">
        {welcome && !searchFirst && tier.limits.visibleMatches > 0
          ? 'Keep getting matches like these'
          : 'Get your best matches sent to you'}
      </h3>
      {/* The search-first dashboard says this just above. */}
      {!searchFirst && (
        <p className="mt-2 text-main">
          {!searchFirst && tier.limits.visibleMatches > 0
            ? `You are on the free plan: your top ${tier.limits.visibleMatches} matches. Subscribe to see every match, get alerts the day jobs land, and save as many jobs as you like.`
            : 'On the free plan you search for jobs yourself. Subscribe and we find the jobs that fit you and tell you the moment they appear, with the fit % and how to apply.'}
        </p>
      )}
      <ul className="mt-3 flex flex-col gap-1 text-sm text-secondary">
        {plan.features.slice(0, 3).map((f) => (
          <li key={f}>· {f}</li>
        ))}
      </ul>
      <div className="mt-4 flex flex-col gap-3 sm:flex-row sm:items-center">
        <Button
          onClick={() => void subscribe()}
          loading={busy}
          disabled={busy}
          data-testid="subscribe-now"
        >
          {busy ? 'Opening checkout…' : `Subscribe for ${price.display}`}
        </Button>
        {onComparePlans && (
          <button type="button" className="link text-sm" onClick={onComparePlans}>
            See plan details
          </button>
        )}
      </div>
      {cardUsd && (
        <p className="mt-2 text-sm text-secondary">
          <button
            type="button"
            className="link"
            onClick={() => void subscribe('USD')}
            disabled={busy}
            data-testid="subscribe-card-usd"
          >
            Pay by card (USD)
          </button>{' '}
          {cardUsd}/month
        </p>
      )}
      <p className="mt-3 text-xs text-secondary">
        {plan.name} plan: renews every month until you cancel.{' '}
        {paymentMethodsSentence(price.methods)} You are only charged after you confirm on the
        payment page.
      </p>
      {error && (
        <p className="callout-danger mt-3" role="alert">
          {error}
        </p>
      )}
    </section>
  );
}

/**
 * A paused monthly plan on the free shortlist: renew it (the outstanding
 * renewal's pay page) to get the full plan back at once.
 */
function PausedPrompt() {
  const { t } = useI18n();
  return (
    <section
      aria-labelledby="paused-prompt-h"
      data-testid="paused-prompt"
      className="rounded-xl border-[1.5px] border-warning bg-warning-soft px-4 py-5 sm:px-6"
    >
      <h3 id="paused-prompt-h" className="text-xl font-bold text-main">
        {t('dash.planPaused')}
      </h3>
      <p className="mt-2 text-main">{t('dash.planPausedHint')}</p>
      <div className="mt-4">
        <PausedRenewAction />
      </div>
    </section>
  );
}
