import { useEffect, useState } from 'react';
import { OFFERED_PLANS, planById, type Plan, type PlanId } from '@/utils/plans';
import { priceNote, useProductPrice } from '@/utils/localPrice';
import { Button } from '@/components/ui/Button';
import { Panel } from './Panel';
import { InvoiceHistory } from './InvoiceHistory';
import { fetchInvoices, type Invoice } from '@/api/billing';
import type { StringKey } from '@/i18n/strings';
import { formatMoney } from '@/utils/money';
import { passDate, renewalOpen } from '@/utils/pass';
import type { RenewState } from '@/hooks/useRenewLink';
import { usePausedRenewal } from '@/hooks/usePausedRenewal';
import { PausedCancelAction } from './PausedCancelAction';
import type { MeSubscription, SubscriptionKind } from '@/api/profile';
import { isPausedSubscriptionStatus } from '@/utils/userStage';

/**
 * The current plan and receipts. A monthly subscription (kind
 * "subscription") renews itself until cancelled: it shows the renewal date
 * and "Cancel renewal". A legacy one-month pass (kind "pass" or unknown)
 * never renews: it offers the next month in its last week and "Stop
 * reminders". A paused subscription (its month ended without a renewal)
 * says so and offers "Renew", which pays the outstanding renewal and
 * brings the plan back at once, and "Cancel plan", which ends it now.
 */
export function BillingPanel({
  plan,
  accessUntil,
  cancelAtPeriodEnd,
  kind,
  renews,
  nextChargeAt,
  pausedSince,
  status,
  renewState,
  onRenew,
  onRestored,
  onOpenCancel,
  t,
  now = Date.now(),
}: {
  plan: PlanId;
  /** End of the current paid period. */
  accessUntil?: string;
  /** Subscription: renewal cancelled. Pass: the "buy another month" reminders are off. */
  cancelAtPeriodEnd?: boolean;
  /** "subscription" for a monthly subscription; "pass" or missing for a legacy one-month pass. */
  kind?: SubscriptionKind;
  /** The subscription will renew (at nextChargeAt). */
  renews?: boolean;
  /** When billing charges the renewal; can be before accessUntil (carried pass days). */
  nextChargeAt?: string;
  /** When a paused plan's paid access ended. */
  pausedSince?: string;
  /** GET /me/subscription status; "paused" means the month ended unrenewed. */
  status?: MeSubscription['status'];
  renewState?: RenewState;
  onRenew: (plan: PlanId) => void;
  /** A paused plan was renewed, cancelled or ended without leaving the page: refetch it. */
  onRestored?: () => void;
  onOpenCancel: () => void;
  t: (k: StringKey, fallback?: string) => string;
  now?: number;
}) {
  const info = planById(plan);
  const listed = useProductPrice(plan);
  const other = OFFERED_PLANS.find((p) => p.id !== plan);
  const [invoices, setInvoices] = useState<Invoice[]>([]);
  const [historyLoading, setHistoryLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    setHistoryLoading(true);
    fetchInvoices()
      .catch(() => [] as Invoice[])
      .then((inv) => {
        if (cancelled) return;
        setInvoices(Array.isArray(inv) ? inv : []);
        setHistoryLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // What this subscriber pays: a subscription renews at the price it started
  // at, which may not be today's list price. Their own last payment says it.
  const paid = invoices.find((i) => i.status === 'paid' && i.plan_id === plan);
  const ownPrice = paid
    ? formatMoney(Math.round(paid.amount * 100), paid.currency)
    : listed.display;
  const price = { display: kind === 'subscription' && historyLoading ? '…' : ownPrice };

  const pausedRenewal = usePausedRenewal(onRestored);

  const until = passDate(accessUntil);
  // Billing's charge date; access can run on past it on carried pass days.
  const renewsOn = passDate(nextChargeAt) || until;
  const starting = renewState?.kind === 'starting';

  if (kind === 'subscription' && isPausedSubscriptionStatus(status)) {
    const since = passDate(pausedSince) || until;
    const renewing = pausedRenewal.state.kind === 'starting';
    return (
      <div className="space-y-6">
        <Panel title={t('settings.sectionSubscription')}>
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0 flex-1">
              <p className="text-main">
                <span className="font-semibold">{info.name}</span>
                <span className="text-secondary"> · {t('dash.monthlySubscription')}</span>
              </p>
              {since && (
                <p className="mt-1 text-sm text-secondary" data-testid="paused-since">
                  {t('dash.pausedSince')} <b className="text-main">{since}</b>
                </p>
              )}
            </div>
            <p className="text-right">
              <span className="text-2xl font-semibold">{price.display}</span>
              <span className="block text-xs text-secondary">{t('dash.perMonthRenewing')}</span>
            </p>
          </div>

          <div className="callout-warn mt-4" role="alert" data-testid="plan-paused">
            <p className="font-semibold">{t('dash.planPaused')}</p>
            <p className="mt-1 text-sm">{t('dash.planPausedHint')}</p>
          </div>
          {pausedRenewal.state.kind === 'error' && (
            <p className="callout-warn mt-4" role="alert" data-testid="renew-error">
              {t(pausedRenewal.state.message)}
            </p>
          )}
          {pausedRenewal.state.kind === 'done' && (
            <p className="callout mt-4" role="status" data-testid="renew-done">
              {t(pausedRenewal.state.message)}
            </p>
          )}

          <div className="mt-4 flex flex-wrap gap-2">
            <Button
              variant="primary"
              size="sm"
              type="button"
              onClick={() => void pausedRenewal.renew()}
              disabled={renewing}
              data-testid="renew-paused"
            >
              {renewing ? t('dash.renewOpening') : t('dash.renewNow')}
            </Button>
            <PausedCancelAction onCancelled={onRestored} />
          </div>
        </Panel>

        <ReceiptsPanel loading={historyLoading} invoices={invoices} t={t} />
      </div>
    );
  }

  if (kind === 'subscription') {
    return (
      <div className="space-y-6">
        <Panel title={t('settings.sectionSubscription')}>
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0 flex-1">
              <p className="text-main">
                <span className="font-semibold">{info.name}</span>
                <span className="text-secondary"> · {t('dash.monthlySubscription')}</span>
              </p>
              <p className="mt-1 text-sm text-secondary" data-testid="access-until">
                {cancelAtPeriodEnd ? (
                  <>
                    {t('dash.renewalCancelledUntil')} <b className="text-main">{until || '—'}</b>
                  </>
                ) : renewsOn && renews ? (
                  <>
                    {t('dash.renewsOn')} <b className="text-main">{renewsOn}</b>
                    {until && until !== renewsOn ? (
                      <>
                        {' · '}
                        {t('dash.accessUntil')} <b className="text-main">{until}</b>
                      </>
                    ) : null}
                  </>
                ) : until ? (
                  <>
                    {t('dash.accessUntil')} <b className="text-main">{until}</b>
                  </>
                ) : (
                  t('dash.active')
                )}
              </p>
            </div>
            <p className="text-right">
              <span className="text-2xl font-semibold">{price.display}</span>
              <span className="block text-xs text-secondary">{t('dash.perMonthRenewing')}</span>
            </p>
          </div>

          <p className="mt-3 text-sm text-secondary">
            {cancelAtPeriodEnd
              ? 'Your subscription will not renew and you will not be charged again.'
              : 'Renews every month until you cancel. If you cancel, you keep access to the end of the month you paid for.'}
          </p>
          {other && <SwitchPlanNote to={other} until={until} cancelled={cancelAtPeriodEnd} />}
          {renewState?.kind === 'subscribed' && (
            <p className="callout mt-4" role="status">
              You already have a monthly subscription, so there is nothing to buy.
              {!cancelAtPeriodEnd && renewsOn ? ` It renews on ${renewsOn}.` : ''}
            </p>
          )}

          <div className="mt-4 flex flex-wrap gap-2">
            {renews && !cancelAtPeriodEnd && (
              <Button
                variant="ghost"
                size="sm"
                type="button"
                onClick={onOpenCancel}
                data-testid="cancel-renewal"
              >
                {t('cancel.renewalTitle')}
              </Button>
            )}
          </div>
        </Panel>

        <ReceiptsPanel loading={historyLoading} invoices={invoices} t={t} />
      </div>
    );
  }

  const canRenew = renewalOpen(accessUntil, now);

  return (
    <div className="space-y-6">
      <Panel title={t('settings.sectionSubscription')}>
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0 flex-1">
            <p className="text-main">
              <span className="font-semibold">{info.name}</span>
              <span className="text-secondary"> · {t('dash.onePass')}</span>
            </p>
            <p className="mt-1 text-sm text-secondary" data-testid="access-until">
              {until ? (
                <>
                  {t('dash.accessUntil')} <b className="text-main">{until}</b>
                </>
              ) : (
                t('dash.active')
              )}
            </p>
          </div>
          <p className="text-right">
            <span className="text-2xl font-semibold">{price.display}</span>
            <span className="block text-xs text-secondary">{t('dash.perMonth')}</span>
          </p>
        </div>

        <p className="mt-3 text-sm text-secondary">
          You pay one month at a time: nothing renews by itself. You can pay for the next month in
          the last week of this one, and it starts when this month ends, so you lose no days. If
          this month ends first, you are on the free plan until you pay again.
          {cancelAtPeriodEnd && ' Reminders are off.'}
        </p>

        {renewState?.kind === 'too_early' && (
          <p className="callout mt-4" role="status">
            Your pass runs until {until || 'the end of the month'}. The next month opens for
            purchase in its last week{cancelAtPeriodEnd ? '' : ", and we'll remind you"}.
          </p>
        )}
        {renewState?.kind === 'error' && (
          <p className="callout-warn mt-4" role="alert">
            {renewState.message}
          </p>
        )}

        {canRenew && priceNote(listed) && (
          <p className="mt-4 text-sm text-secondary" data-testid="price-note">
            {priceNote(listed)}
          </p>
        )}
        <div className="mt-4 flex flex-wrap gap-2">
          {canRenew && (
            <Button
              variant="primary"
              size="sm"
              type="button"
              onClick={() => onRenew(plan)}
              disabled={starting}
              data-testid="buy-next-month"
            >
              {starting ? 'Opening checkout…' : `${t('dash.buyNextMonth')} · ${listed.display}`}
            </Button>
          )}
          {!cancelAtPeriodEnd && (
            <Button variant="ghost" size="sm" type="button" onClick={onOpenCancel}>
              {t('cancel.title')}
            </Button>
          )}
        </div>
      </Panel>

      <ReceiptsPanel loading={historyLoading} invoices={invoices} t={t} />
    </div>
  );
}

/**
 * How to move to the other plan. Billing holds one subscription at a time
 * (checkout refuses a second while one is active), so nobody pays for two.
 */
function SwitchPlanNote({
  to,
  until,
  cancelled,
}: {
  to: Plan;
  until: string;
  cancelled?: boolean;
}) {
  const price = useProductPrice(to.id);
  return (
    <p className="mt-3 text-sm text-secondary" data-testid="switch-plan">
      Want {to.name} ({price.display} a month)?{' '}
      {cancelled ? 'Choose it' : 'Cancel the renewal, then choose it'} when this month ends
      {until ? ` on ${until}` : ''}. You never pay for two plans at once.
    </p>
  );
}

function ReceiptsPanel({
  loading,
  invoices,
  t,
}: {
  loading: boolean;
  invoices: Invoice[];
  t: (k: StringKey, fallback?: string) => string;
}) {
  return (
    <Panel title={t('invoice.receiptsTitle')}>
      <p className="mb-3 text-xs text-secondary">
        Payment history for your account. Download a receipt when a PDF link is available.
      </p>
      {loading ? (
        <p className="text-sm text-secondary">{t('common.loading')}</p>
      ) : (
        <InvoiceHistory invoices={invoices} t={t} />
      )}
    </Panel>
  );
}
