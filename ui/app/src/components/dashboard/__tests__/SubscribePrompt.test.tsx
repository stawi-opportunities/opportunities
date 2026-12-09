import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { SubscribePrompt } from '../SubscribePrompt';
import * as checkout from '@/utils/checkout';
import * as billing from '@/api/billing';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { tierAccess } from '@/utils/freeTier';
import { OFFERED_PLANS } from '@/utils/plans';

// Hosted checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: vi.fn(),
  stashPendingPrompt: vi.fn(),
}));
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;
vi.mock('@/api/billing', () => ({ renewPausedPlan: vi.fn() }));
const renewPausedPlan = billing.renewPausedPlan as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  startCheckout.mockResolvedValue({});
});

describe('SubscribePrompt', () => {
  it('free seeker: catalog plan and price, checkout for that plan', async () => {
    const plan = OFFERED_PLANS[0]!;
    render(<SubscribePrompt tier={tierAccess('none')} welcome />);
    // The shipped free tier has no shortlist (visibleMatches 0): the search-first heading.
    expect(screen.getByText('Get your best matches sent to you')).toBeVisible();
    const btn = screen.getByTestId('subscribe-now');
    expect(btn).toHaveTextContent(`Subscribe for US$${plan.price}`);
    expect(
      screen.getByText(new RegExp(`${plan.name} plan: renews every month until you cancel`))
    ).toBeVisible();
    fireEvent.click(btn);
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: plan.id }));
  });

  it('paid seeker: nothing', () => {
    const { container } = render(<SubscribePrompt tier={tierAccess('active')} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('paused plan: offers its renewal, never a second subscription', async () => {
    renewPausedPlan.mockRejectedValue(new Error('409 payment_in_progress'));
    render(
      <QueryClientProvider client={new QueryClient()}>
        <SubscribePrompt tier={tierAccess('paused')} />
      </QueryClientProvider>
    );
    expect(screen.getByTestId('paused-prompt')).toHaveTextContent(
      'Your plan is paused — renew to continue'
    );
    expect(screen.queryByTestId('subscribe-now')).toBeNull();
    fireEvent.click(screen.getByTestId('renew-paused'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Approve it on your phone');
    expect(renewPausedPlan).toHaveBeenCalledOnce();
    expect(startCheckout).not.toHaveBeenCalled();
  });

  it('a failed checkout is shown, not charged, and can be retried', async () => {
    startCheckout.mockRejectedValueOnce(new Error('HTTP 502'));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    fireEvent.click(screen.getByTestId('subscribe-now'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      "We couldn't open checkout (HTTP 502). You have not been charged."
    );
    fireEvent.click(screen.getByTestId('subscribe-now'));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledTimes(2));
  });
});
