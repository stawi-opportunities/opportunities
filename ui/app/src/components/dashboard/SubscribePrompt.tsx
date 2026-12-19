import { useState } from 'react';
import { PlanOptions } from '@/components/billing/PlanOptions';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { PriceChangedError } from '@/utils/priceChanged';
import { OFFERED_PLANS, type PlanId } from '@/utils/plans';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import { productPriceFrom, useBillingPlans } from '@/utils/localPrice';
import type { TierAccess } from '@/utils/freeTier';
import { PausedRenewAction } from '@/components/dashboard/PausedRenewAction';
import { useI18n } from '@/i18n/I18nProvider';

/**
 * The subscription step after onboarding: a free seeker has seen their top
 * matches; to keep using Stawi CV fully they subscribe. Plans and prices come
 * from the price list (ui/data/plans.json, through PlanOptions), priced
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
  const price = productPriceFrom(useBillingPlans(), OFFERED_PLANS[0]!.id);
  const [busyPlan, setBusyPlan] = useState<PlanId | null>(null);
  const [error, setError] = useState<string | null>(null);
  if (tier.paid) return null;
  if (tier.paused) return <PausedPrompt />;

  async function subscribe(plan: PlanId, currency?: 'USD') {
    if (busyPlan) return;
    setBusyPlan(plan);
    setError(null);
    try {
      await startCheckoutAndNavigate(currency ? { plan_id: plan, currency } : { plan_id: plan });
    } catch (e) {
      setError(
        e instanceof PriceChangedError
          ? e.message
          : `We couldn't open checkout (${e instanceof Error && e.message ? e.message : 'network error'}). You have not been charged.`
      );
      setBusyPlan(null);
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
      <div className="mt-4">
        <PlanOptions
          headingLevel={4}
          busyPlan={busyPlan}
          onSubscribe={(plan, currency) => void subscribe(plan, currency)}
        />
      </div>
      {onComparePlans && (
        <button type="button" className="link mt-3 text-sm" onClick={onComparePlans}>
          See plan details
        </button>
      )}
      <p className="mt-3 text-xs text-secondary">
        Renews every month until you cancel. {paymentMethodsSentence(price.methods)} You are only
        charged after you confirm on the payment page.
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
