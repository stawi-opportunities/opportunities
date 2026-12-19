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
  renewPausedPlan: vi.fn(),
}));
const cancelSubscription = billing.cancelSubscription as ReturnType<typeof vi.fn>;
const renewPausedPlan = billing.renewPausedPlan as ReturnType<typeof vi.fn>;

const t = (k: StringKey) => CATALOG.en[k];
const NOW = Date.parse('2026-12-25T12:00:00Z');
// Three days left: inside the legacy "buy next month" window.
const UNTIL = '2026-12-28T00:00:00Z';
// Formatted in the test runner's locale, as the reader would see it.
const DATE = passDate(UNTIL);

function panel(props: Partial<Parameters<typeof BillingPanel>[0]> = {}) {
  const handlers = { onRenew: vi.fn(), onOpenCancel: vi.fn() };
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

  it('an unexpected receipts answer leaves the panel up, at the list price', async () => {
    vi.mocked(billing.fetchInvoices).mockResolvedValueOnce({ items: [] } as never);
    panel({ kind: 'subscription', renews: true, status: 'active' });
    expect(await screen.findByText('US$11')).toBeInTheDocument();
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

describe('BillingPanel: paused monthly subscription', () => {
  const ENDED = '2026-12-20T00:00:00Z';
  const paused = (props: Partial<Parameters<typeof BillingPanel>[0]> = {}) =>
    panel({
      kind: 'subscription',
      renews: false,
      status: 'paused',
      accessUntil: ENDED,
      pausedSince: ENDED,
      ...props,
    });

  it('says the plan is paused, since when, and offers only "Renew"', () => {
    paused();
    expect(screen.getByTestId('plan-paused')).toHaveTextContent(
      'Your plan is paused — renew to continue'
    );
    expect(screen.getByTestId('paused-since')).toHaveTextContent(`Paused since ${passDate(ENDED)}`);
    expect(screen.queryByTestId('access-until')).toBeNull();
    expect(screen.queryByTestId('cancel-renewal')).toBeNull();
    expect(screen.queryByTestId('buy-next-month')).toBeNull();
    expect(screen.getByTestId('renew-paused')).toHaveTextContent('Renew');
  });

  it('"Renew" sends the payer to the renewal pay page and remembers it for the return', async () => {
    const assign = vi.fn();
    const original = window.location;
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { ...original, assign },
    });
    try {
      renewPausedPlan.mockResolvedValue({
        status: 'redirect',
        redirect_url: 'https://pay.test/c/renew',
        prompt_id: 'sess_r1',
      });
      paused();
      fireEvent.click(screen.getByTestId('renew-paused'));
      await waitFor(() => expect(assign).toHaveBeenCalledWith('https://pay.test/c/renew'));
      expect(localStorage.getItem('stawi.billing.pending_prompt_id')).toBe('sess_r1');
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: original });
      localStorage.clear();
    }
  });

  it('already paid: the plan is back and the subscription is refetched', async () => {
    renewPausedPlan.mockResolvedValue({ status: 'active', access_until: '2027-01-25T00:00:00Z' });
    const onRestored = vi.fn();
    paused({ onRestored });
    fireEvent.click(screen.getByTestId('renew-paused'));
    await waitFor(() =>
      expect(screen.getByTestId('renew-done')).toHaveTextContent('Your plan is active again.')
    );
    expect(onRestored).toHaveBeenCalledOnce();
  });

  it.each([
    [
      'payment_in_progress',
      'A payment request for your renewal is waiting. Approve it on your phone, or try again in a few minutes.',
    ],
    ['no_outstanding_invoice', 'Your renewal is not ready to pay yet. Try again in a few minutes.'],
    ['plan_ended', 'This plan has ended. Choose a plan to subscribe again.'],
    [
      'boom',
      "We couldn't open the payment. Check your phone or your dashboard before trying again.",
    ],
  ])('a %s refusal says what to do', async (code, message) => {
    renewPausedPlan.mockRejectedValue(new Error(`409 ${code}`));
    paused();
    fireEvent.click(screen.getByTestId('renew-paused'));
    await waitFor(() => expect(screen.getByTestId('renew-error')).toHaveTextContent(message));
    expect(screen.getByTestId('renew-paused')).not.toBeDisabled();
  });
});

describe('BillingPanel: cancelling a paused plan', () => {
  const ENDED = '2026-12-20T00:00:00Z';
  const paused = (onRestored = vi.fn()) => {
    panel({
      kind: 'subscription',
      renews: false,
      status: 'paused',
      accessUntil: ENDED,
      pausedSince: ENDED,
      onRestored,
    });
    return onRestored;
  };

  it('asks first; keeping the plan changes nothing', () => {
    paused();
    fireEvent.click(screen.getByTestId('cancel-paused'));
    const dialog = screen.getByRole('dialog', { name: 'Cancel your paused plan?' });
    expect(dialog).toHaveTextContent("It ends now and you won't be charged.");
    fireEvent.click(screen.getByRole('button', { name: 'Keep my plan' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(cancelSubscription).not.toHaveBeenCalled();
  });

  it('cancels now and refreshes the subscription when closed', async () => {
    cancelSubscription.mockResolvedValue({ success: true, access_until: ENDED });
    const onRestored = paused();
    fireEvent.click(screen.getByTestId('cancel-paused'));
    fireEvent.click(screen.getByTestId('confirm-cancel-paused'));
    await waitFor(() =>
      expect(screen.getByRole('dialog')).toHaveTextContent('Your plan is cancelled')
    );
    expect(cancelSubscription).toHaveBeenCalledWith({ reason: 'paused' });
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    expect(onRestored).toHaveBeenCalledOnce();
  });

  it('cannot be closed while the cancel is in flight', async () => {
    let finish: (v: unknown) => void = () => {};
    cancelSubscription.mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const onRestored = paused();
    fireEvent.click(screen.getByTestId('cancel-paused'));
    fireEvent.click(screen.getByTestId('confirm-cancel-paused'));
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Keep my plan' })).toBeDisabled();
    finish({ success: true, access_until: '' });
    await waitFor(() =>
      expect(screen.getByRole('dialog')).toHaveTextContent('Your plan is cancelled')
    );
    expect(onRestored).not.toHaveBeenCalled();
  });

  it('a plan that already ended refreshes instead of showing an error', async () => {
    cancelSubscription.mockRejectedValueOnce(new Error('409 not_subscribed'));
    const onRestored = paused();
    fireEvent.click(screen.getByTestId('cancel-paused'));
    fireEvent.click(screen.getByTestId('confirm-cancel-paused'));
    await waitFor(() => expect(onRestored).toHaveBeenCalledOnce());
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('a failed cancel says so neutrally and can be retried', async () => {
    cancelSubscription.mockRejectedValueOnce(new Error('502'));
    const onRestored = paused();
    fireEvent.click(screen.getByTestId('cancel-paused'));
    fireEvent.click(screen.getByTestId('confirm-cancel-paused'));
    await waitFor(() =>
      expect(screen.getByRole('dialog')).toHaveTextContent(
        "We couldn't confirm the cancellation. Please try again in a moment."
      )
    );
    expect(onRestored).not.toHaveBeenCalled();
    expect(screen.getByTestId('confirm-cancel-paused')).not.toBeDisabled();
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
