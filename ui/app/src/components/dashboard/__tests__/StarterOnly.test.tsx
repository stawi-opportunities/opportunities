import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as checkout from '@/utils/checkout';
import { CompletePaymentPanel } from '../CompletePaymentPanel';
import { BillingPanel } from '../BillingPanel';

// Checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/billing', () => ({
  fetchInvoices: vi.fn().mockResolvedValue([]),
  renewPausedPlan: vi.fn(),
}));
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  startCheckout.mockResolvedValue({});
});

describe('Starter is the only plan on offer', () => {
  it('a pending Managed signup is finished on Starter, not a $200 checkout', async () => {
    render(<CompletePaymentPanel plan="managed" status="none" />);
    expect(screen.getByText(/Finish setting up your Starter plan/)).toBeInTheDocument();
    expect(screen.queryByText(/\$200/)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: /Pay US\$10\/mo/ }));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' }));
  });

  it('a paused subscriber renews their own plan, never a Starter checkout', () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <CompletePaymentPanel plan="managed" status="paused" />
      </QueryClientProvider>
    );
    expect(screen.getByTestId('renew-paused')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Pay / })).toBeNull();
    expect(screen.queryByText(/Finish setting up your Starter plan/)).toBeNull();
  });

  it('a Starter subscriber is not offered a dead-end "Change plan"', async () => {
    render(
      <BillingPanel
        plan="starter"
        onRenew={vi.fn()}
        onOpenPlanChange={vi.fn()}
        onOpenCancel={vi.fn()}
        t={(k, fallback) => fallback ?? k}
      />
    );
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'cancel.title' })).toBeInTheDocument()
    );
    expect(screen.queryByRole('button', { name: 'dash.changePlan' })).toBeNull();
  });
});
