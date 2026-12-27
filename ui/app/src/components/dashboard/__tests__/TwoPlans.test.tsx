import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as checkout from '@/utils/checkout';
import { CompletePaymentPanel } from '../CompletePaymentPanel';
import * as billing from '@/api/billing';
import { planById, supportLine } from '@/utils/plans';
import { BillingPanel } from '../BillingPanel';

// Checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/billing', () => ({
  fetchInvoices: vi.fn().mockResolvedValue([]),
  renewPausedPlan: vi.fn(),
}));
const fetchInvoices = billing.fetchInvoices as ReturnType<typeof vi.fn>;
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  startCheckout.mockResolvedValue({});
  fetchInvoices.mockResolvedValue([]);
});

describe('the two plans on the dashboard', () => {
  it('a pending Managed signup is finished on Managed, saying what the team will do', async () => {
    render(<CompletePaymentPanel plan="managed" status="none" />);
    expect(screen.getByText(/Finish setting up your Managed plan/)).toBeInTheDocument();
    expect(screen.getByText(/Our team will use your profile and CV/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Pay US\$97\/mo/ }));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'managed' }));
  });

  it('a paused subscriber renews their own plan, never a new checkout', () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <CompletePaymentPanel plan="managed" status="paused" />
      </QueryClientProvider>
    );
    expect(screen.getByTestId('renew-paused')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Pay / })).toBeNull();
  });

  const panel = (over: Partial<Parameters<typeof BillingPanel>[0]> = {}) =>
    render(
      <BillingPanel
        plan="starter"
        kind="subscription"
        renews
        status="active"
        accessUntil="2026-12-28T00:00:00Z"
        onRenew={vi.fn()}
        onOpenCancel={vi.fn()}
        t={(k, fallback) => fallback ?? k}
        {...over}
      />
    );

  it('a Starter subscriber is told how to move to Managed without paying for both', async () => {
    panel();
    const note = await screen.findByTestId('switch-plan');
    expect(note).toHaveTextContent(
      'Want Managed (US$97 a month)? Cancel the renewal, then choose it when this month ends'
    );
    expect(note).toHaveTextContent('You never pay for two plans at once.');
    expect(await screen.findByText('US$11')).toBeInTheDocument();
    expect(startCheckout).not.toHaveBeenCalled();
  });

  it('an earlier subscriber sees the price they pay, not the new list price', async () => {
    fetchInvoices.mockResolvedValue([
      { id: 'r', date: '', amount: 7, currency: 'USD', status: 'paid', plan_id: 'ats_report' },
      { id: 'i', date: '', amount: 1300, currency: 'KES', status: 'paid', plan_id: 'starter' },
    ]);
    panel();
    await waitFor(() => expect(screen.getAllByText('KES 1,300').length).toBeGreaterThan(0));
    expect(screen.queryByText('US$11')).toBeNull();
  });
});

describe('the Managed contact line', () => {
  it('offers a call only once there is a number, else the support email', () => {
    const managed = planById('managed');
    const line = { phone: 'Call us directly for help:', email: 'Write to us for help:' };
    const supportEmail = 'hello@stawicv.com';
    expect(supportLine(line, { supportPhone: '', supportEmail })).toBe(
      'Write to us for help: hello@stawicv.com'
    );
    expect(supportLine(line, { supportPhone: '+254700000000', supportEmail })).toBe(
      'Call us directly for help: +254700000000'
    );
    expect(managed.features).toContain(supportLine(line));
  });
});
