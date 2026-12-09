import type { ReactNode } from 'react';
import { Button } from '@/components/ui/Button';
import { UsdCardOption } from '@/components/billing/UsdCardOption';
import { FREE_TIER } from '@design/brand';
import { planById, type PlanId } from '@/utils/plans';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import type { ProductPrice } from '@/utils/localPrice';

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

function Tick({ on }: { on: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={`mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full text-xs font-bold ${
        on ? 'bg-brand text-brand-on' : 'bg-surface-muted text-secondary'
      }`}
    >
      {on ? '✓' : '–'}
    </span>
  );
}

/**
 * The end of onboarding for a seeker without a plan: free and the paid plan
 * side by side (stacked on a phone) at the visitor's local price, one tap to
 * checkout, and "Continue free" always visible as the second choice. No
 * countdowns, no invented numbers: the lines come from the plan and the
 * free tier data files.
 */
export function PlanComparison({
  plan,
  price,
  submitting,
  error,
  onSubscribe,
  onContinueFree,
  continueFreeLabel = 'Continue free',
}: {
  plan: PlanId;
  price: ProductPrice;
  submitting: boolean;
  error?: ReactNode;
  /** currency: "USD" for the card-in-USD option, else the shown price's. */
  onSubscribe: (currency?: string) => void;
  onContinueFree: () => void;
  continueFreeLabel?: string;
}) {
  const p = planById(plan);
  const free = freeTierLines();
  const freeMissing = freeTierMissing();
  return (
    <div className="flex flex-col gap-5" data-testid="plan-comparison">
      <div className="grid gap-4 sm:grid-cols-2">
        <section
          aria-labelledby="plan-paid-title"
          className="relative flex flex-col gap-3 rounded-2xl border-2 border-brand bg-brand-soft p-5 sm:order-2"
          data-plan={p.id}
        >
          <p className="absolute -top-3 left-5 rounded-full bg-brand px-3 py-0.5 text-xs font-bold text-brand-on">
            Best for finding work fast
          </p>
          <div className="flex items-baseline justify-between gap-3">
            <h2 id="plan-paid-title" className="text-xl font-bold text-main">
              {p.name}
            </h2>
            <p className="text-right">
              <span className="text-2xl font-bold text-main" data-testid="plan-price">
                {price.display}
              </span>
              <span className="block text-xs font-medium text-secondary">a month</span>
            </p>
          </div>
          <p className="text-sm text-secondary">{p.tagline}</p>
          <ul className="flex flex-col gap-2" aria-label={`${p.name} includes`}>
            {p.features.map((f) => (
              <li key={f} className="flex gap-2 text-sm text-main">
                <Tick on />
                <span>{f}</span>
              </li>
            ))}
          </ul>
        </section>

        <section
          aria-labelledby="plan-free-title"
          className="flex flex-col gap-3 rounded-2xl border-[1.5px] border-muted bg-surface p-5 sm:order-1"
          data-plan="free"
        >
          <div className="flex items-baseline justify-between gap-3">
            <h2 id="plan-free-title" className="text-xl font-bold text-main">
              Free
            </h2>
          </div>
          <p className="text-sm text-secondary">Look for jobs yourself.</p>
          <ul className="flex flex-col gap-2" aria-label="Free includes">
            {free.map((f) => (
              <li key={f} className="flex gap-2 text-sm text-main">
                <Tick on />
                <span>{f}</span>
              </li>
            ))}
            {freeMissing && (
              <li className="flex gap-2 text-sm text-secondary">
                <Tick on={false} />
                <span>{freeMissing}</span>
              </li>
            )}
          </ul>
        </section>
      </div>

      <div className="flex flex-col gap-3">
        <Button
          size="lg"
          block
          onClick={() => onSubscribe(price.currency || undefined)}
          disabled={submitting}
          loading={submitting}
          data-testid="confirm-payment"
        >
          {submitting ? 'Opening checkout…' : `Subscribe: ${price.display} a month`}
        </Button>
        <UsdCardOption
          usd={price.usdCard}
          disabled={submitting}
          onClick={() => onSubscribe('USD')}
          className="min-h-[2.75rem] self-center"
        />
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
        <Button
          variant="secondary"
          size="lg"
          block
          disabled={submitting}
          onClick={onContinueFree}
          data-testid="start-free"
        >
          {continueFreeLabel}
        </Button>
      </div>
    </div>
  );
}
