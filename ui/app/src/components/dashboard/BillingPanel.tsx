import { useEffect, useState } from 'react';
import { OFFERED_PLANS, planById, type PlanId } from '@/utils/plans';
import { useProductPrice } from '@/utils/localPrice';
import { Button } from '@/components/ui/Button';
import { Panel } from './Panel';
import { InvoiceHistory } from './InvoiceHistory';
import { fetchInvoices, type Invoice } from '@/api/billing';
import type { StringKey } from '@/i18n/strings';
import { passDate, renewalOpen } from '@/utils/pass';
import type { RenewState } from '@/hooks/useRenewLink';
import type { MeSubscription, SubscriptionKind } from '@/api/profile';

/**
 * The current plan and receipts. A monthly subscription (kind
 * "subscription") renews itself until cancelled: it shows the renewal date
 * and "Cancel renewal". A legacy one-month pass (kind "pass" or unknown)
 * never renews: it offers the next month in its last week and "Stop
 * reminders".
 */
export function BillingPanel({
  plan,
  accessUntil,
  cancelAtPeriodEnd,
  kind,
  renews,
  nextChargeAt,
  status,
  renewState,
  onRenew,
  onOpenPlanChange,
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
  /** GET /me/subscription status; "past_due" means a renewal payment is due. */
  status?: MeSubscription['status'];
  renewState?: RenewState;
  onRenew: (plan: PlanId) => void;
  onOpenPlanChange: () => void;
  onOpenCancel: () => void;
  t: (k: StringKey, fallback?: string) => string;
  now?: number;
}) {
  const info = planById(plan);
  const price = useProductPrice(plan);
  // Only offer a plan change when another plan is actually on offer.
  const canChangePlan = OFFERED_PLANS.some((p) => p.id !== plan);
  const [invoices, setInvoices] = useState<Invoice[]>([]);
  const [historyLoading, setHistoryLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    setHistoryLoading(true);
    fetchInvoices()
      .catch(() => [] as Invoice[])
      .then((inv) => {
        if (cancelled) return;
        setInvoices(inv);
        setHistoryLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const until = passDate(accessUntil);
  // Billing's charge date; access can run on past it on carried pass days.
  const renewsOn = passDate(nextChargeAt) || until;
  const starting = renewState?.kind === 'starting';

  if (kind === 'subscription') {
    const pastDue = status === 'past_due';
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

          {pastDue && (
            <p className="callout-warn mt-4" role="alert" data-testid="renewal-due">
              {t('dash.renewalDue')}
            </p>
          )}
          <p className="mt-3 text-sm text-secondary">
            {cancelAtPeriodEnd
              ? 'Your subscription will not renew and you will not be charged again.'
              : 'Renews every month until you cancel. If you cancel, you keep access to the end of the month you paid for.'}
          </p>
          {renewState?.kind === 'subscribed' && (
            <p className="callout mt-4" role="status">
              You already have a monthly subscription, so there is nothing to buy.
              {!cancelAtPeriodEnd && renewsOn ? ` It renews on ${renewsOn}.` : ''}
            </p>
          )}

          <div className="mt-4 flex flex-wrap gap-2">
            {canChangePlan && (
              <Button variant="primary" size="sm" type="button" onClick={onOpenPlanChange}>
                {t('dash.changePlan')}
              </Button>
            )}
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
          Passes do not renew on their own and you are never charged again. You can buy the next
          month in the last week of this one; it starts when this pass ends.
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
              {starting ? 'Opening checkout…' : t('dash.buyNextMonth')}
            </Button>
          )}
          {canChangePlan && (
            <Button
              variant={canRenew ? 'secondary' : 'primary'}
              size="sm"
              type="button"
              onClick={onOpenPlanChange}
            >
              {t('dash.changePlan')}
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
