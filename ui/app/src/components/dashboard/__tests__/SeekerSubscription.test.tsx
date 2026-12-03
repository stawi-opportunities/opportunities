import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import * as billing from '@/api/billing';
import { BillingPanel } from '../BillingPanel';
import { CancelSubscriptionModal } from '../CancelSubscriptionModal';
import { CATALOG, type StringKey } from '@/i18n/strings';
import { passDate } from '@/utils/pass';

// Billing is an external service: the HTTP boundary is stubbed.
vi.mock('@/api/billing', () => ({
  fetchInvoices: vi.fn().mockResolvedValue([]),
  cancelSubscription: vi.fn(),
}));
const cancelSubscription = billing.cancelSubscription as ReturnType<typeof vi.fn>;

const t = (k: StringKey) => CATALOG.en[k];
const NOW = Date.parse('2026-12-25T12:00:00Z');
// Three days left: inside the legacy "buy next month" window.
const UNTIL = '2026-12-28T00:00:00Z';
// Formatted in the test runner's locale, as the reader would see it.
const DATE = passDate(UNTIL);

function panel(props: Partial<Parameters<typeof BillingPanel>[0]> = {}) {
  const handlers = { onRenew: vi.fn(), onOpenPlanChange: vi.fn(), onOpenCancel: vi.fn() };
  render(
    <BillingPanel plan="starter" accessUntil={UNTIL} now={NOW} t={t} {...handlers} {...props} />
  );
  return handlers;
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe('BillingPanel: monthly subscription', () => {
  it('shows the renewal date and "Cancel renewal", never "Buy next month"', async () => {
    const h = panel({ kind: 'subscription', renews: true, status: 'active' });
    expect(screen.getByText(/Monthly subscription/)).toBeInTheDocument();
    expect(screen.getByTestId('access-until')).toHaveTextContent(`Renews on ${DATE}`);
    expect(screen.queryByTestId('buy-next-month')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Stop reminders' })).toBeNull();
    expect(screen.queryByTestId('renewal-due')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel renewal' }));
    expect(h.onOpenCancel).toHaveBeenCalledOnce();
    await waitFor(() => expect(billing.fetchInvoices).toHaveBeenCalled());
  });

  it("carried pass days: renews on billing's charge date, access runs on to the period end", () => {
    const charge = '2026-12-20T00:00:00Z';
    panel({ kind: 'subscription', renews: true, status: 'active', nextChargeAt: charge });
    expect(screen.getByTestId('access-until')).toHaveTextContent(
      `Renews on ${passDate(charge)} · Access until ${DATE}`
    );
  });

  it('a charge date equal to the access end shows one date', () => {
    panel({ kind: 'subscription', renews: true, status: 'active', nextChargeAt: UNTIL });
    expect(screen.getByTestId('access-until')).toHaveTextContent(`Renews on ${DATE}`);
    expect(screen.getByTestId('access-until')).not.toHaveTextContent('Access until');
  });

  it('a renew link for a subscriber names the charge date', () => {
    const charge = '2026-12-20T00:00:00Z';
    panel({
      kind: 'subscription',
      renews: true,
      status: 'active',
      nextChargeAt: charge,
      renewState: { kind: 'subscribed', plan: 'starter' },
    });
    expect(screen.getByRole('status')).toHaveTextContent(`It renews on ${passDate(charge)}.`);
  });

  it('after cancelling: access until the date, no cancel button', () => {
    panel({ kind: 'subscription', renews: false, cancelAtPeriodEnd: true, status: 'active' });
    expect(screen.getByTestId('access-until')).toHaveTextContent(
      `Renewal cancelled. Access until ${DATE}`
    );
    expect(screen.queryByRole('button', { name: 'Cancel renewal' })).toBeNull();
    expect(screen.queryByTestId('buy-next-month')).toBeNull();
  });

  it('past due: says the renewal payment is due and where the pay link is', () => {
    panel({ kind: 'subscription', renews: true, status: 'past_due' });
    expect(screen.getByTestId('renewal-due')).toHaveTextContent(
      'Your renewal payment is due. Check your email for the pay link.'
    );
    expect(screen.queryByTestId('buy-next-month')).toBeNull();
  });

  it('a renew link for a subscriber explains there is nothing to buy', () => {
    panel({
      kind: 'subscription',
      renews: true,
      status: 'active',
      renewState: { kind: 'subscribed', plan: 'starter' },
    });
    expect(screen.getByRole('status')).toHaveTextContent(
      `You already have a monthly subscription, so there is nothing to buy. It renews on ${DATE}.`
    );
  });
});

describe('BillingPanel: legacy one-month pass', () => {
  it.each([['pass' as const], [undefined]])(
    'kind %s keeps the pass copy, "Buy next month" and "Stop reminders"',
    (kind) => {
      const h = panel({ kind, status: 'active' });
      expect(screen.getByText(/one-month pass/)).toBeInTheDocument();
      expect(screen.getByText(/Passes do not renew on their own/)).toBeInTheDocument();
      expect(screen.getByTestId('access-until')).toHaveTextContent(`Access until ${DATE}`);
      fireEvent.click(screen.getByTestId('buy-next-month'));
      expect(h.onRenew).toHaveBeenCalledWith('starter');
      expect(screen.getByRole('button', { name: 'Stop reminders' })).toBeInTheDocument();
      expect(screen.queryByRole('button', { name: 'Cancel renewal' })).toBeNull();
    }
  );
});

describe('CancelSubscriptionModal', () => {
  async function confirm() {
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await screen.findByRole('heading', { level: 2 });
  }

  it('subscription: cancels the renewal, keeps access to the paid date', async () => {
    cancelSubscription.mockResolvedValue({ success: true, access_until: UNTIL });
    const onSuccess = vi.fn();
    render(
      <CancelSubscriptionModal
        kind="subscription"
        accessUntil={UNTIL}
        onClose={vi.fn()}
        onSuccess={onSuccess}
        t={t}
      />
    );
    expect(screen.getByRole('dialog', { name: 'Cancel renewal' })).toBeInTheDocument();
    await confirm();
    expect(screen.getByRole('heading', { name: 'Cancel renewal?' })).toBeInTheDocument();
    expect(
      screen.getByText(
        `Your subscription will not renew. You keep access until ${DATE} and won't be charged again.`
      )
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Cancel renewal' }));
    expect(await screen.findByRole('heading', { name: 'Renewal cancelled' })).toBeInTheDocument();
    expect(screen.getByText(new RegExp(`Your access continues until ${DATE}`))).toBeInTheDocument();
    expect(cancelSubscription).toHaveBeenCalledOnce();
    expect(onSuccess).toHaveBeenCalledOnce();
  });

  it.each([['pass' as const], [undefined]])('legacy pass (%s): stops reminders', async (kind) => {
    cancelSubscription.mockResolvedValue({ success: true, access_until: UNTIL });
    render(
      <CancelSubscriptionModal
        kind={kind}
        accessUntil={UNTIL}
        onClose={vi.fn()}
        onSuccess={vi.fn()}
        t={t}
      />
    );
    expect(screen.getByRole('dialog', { name: 'Stop reminders' })).toBeInTheDocument();
    await confirm();
    expect(screen.getByRole('heading', { name: 'Stop the reminders?' })).toBeInTheDocument();
    expect(screen.getByText(/Your pass does not renew/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Stop reminders' }));
    expect(await screen.findByRole('heading', { name: 'Reminders stopped' })).toBeInTheDocument();
  });
});
