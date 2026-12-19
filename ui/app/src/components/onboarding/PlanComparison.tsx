import type { ReactNode } from 'react';
import { PlanOptions } from '@/components/billing/PlanOptions';
import { FREE_TIER } from '@design/brand';
import { OFFERED_PLANS, type PlanId } from '@/utils/plans';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import { productPriceFrom, useBillingPlans } from '@/utils/localPrice';

/**
 * What a free account gets, in plain words, from ui/data/free_tier.json (so
 * this never promises more, or less, than the server gives).
 */
export function freeTierLines(tier = FREE_TIER): string[] {
  const days = Math.max(1, Math.round(tier.alertDelayHours / 24));
  const lines = ['Search and browse every job yourself'];
  if (tier.visibleMatches > 0) {
    lines.push(
      tier.visibleMatches === 1
        ? 'Your best match, without a fit score'
        : `Your top ${tier.visibleMatches} matches, without fit scores`
    );
    lines.push(`Match alerts about ${days} ${days === 1 ? 'day' : 'days'} late`);
  } else {
    lines.push(`One sample match, about ${days} ${days === 1 ? 'day' : 'days'} after you join`);
  }
  lines.push(`Save up to ${tier.savedJobsLimit} jobs`);
  return lines;
}

/** What a free account does not get, as one plain line ('' when nothing). */
export function freeTierMissing(tier = FREE_TIER): string {
  const missing: string[] = [];
  if (!tier.fitScore) missing.push('fit scores');
  if (!tier.directApply) missing.push('apply links');
  if (tier.alertDelayHours > 0) missing.push('instant alerts');
  if (!missing.length) return '';
  const list =
    missing.length === 1
      ? missing[0]
      : `${missing.slice(0, -1).join(', ')} or ${missing[missing.length - 1]}`;
  return `No ${list}`;
}

/**
 * The end of onboarding for a seeker without a plan: the subscriptions at
 * the visitor's local price, each one tap to checkout, and what stays free
 * as a plain line below. No countdowns, no invented numbers: the lines come
 * from the plan and the free tier data files.
 */
export function PlanComparison({
  busyPlan,
  error,
  onSubscribe,
}: {
  busyPlan: PlanId | null;
  error?: ReactNode;
  onSubscribe: (plan: PlanId, currency?: 'USD') => void;
}) {
  const price = productPriceFrom(useBillingPlans(), OFFERED_PLANS[0]!.id);
  const freeMissing = freeTierMissing();
  return (
    <div className="flex flex-col gap-5" data-testid="plan-comparison">
      <PlanOptions busyPlan={busyPlan} onSubscribe={onSubscribe} />
      {error}
      <p className="text-center text-sm text-secondary">
        Renews every month until you cancel. You are only charged after you confirm on the payment
        page. {paymentMethodsSentence(price.methods)}{' '}
        <a href="/terms/" className="link">
          Terms
        </a>{' '}
        ·{' '}
        <a href="/privacy/" className="link">
          Privacy
        </a>
      </p>
      <p className="text-center text-sm text-secondary" data-testid="plan-free">
        <strong className="text-main">Without a plan:</strong> {freeTierLines().join(' · ')}
        {freeMissing && ` · ${freeMissing}`}
      </p>
    </div>
  );
}
