import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { SubscribePrompt } from '../SubscribePrompt';
import * as checkout from '@/utils/checkout';
import * as billing from '@/api/billing';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { tierAccess } from '@/utils/freeTier';
import { OFFERED_PLANS } from '@/utils/plans';
import { resetBillingPlansCache } from '@/utils/localPrice';

// Hosted checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: vi.fn(),
  stashPendingPrompt: vi.fn(),
}));
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;
vi.mock('@/api/billing', () => ({ renewPausedPlan: vi.fn(), fetchBillingPlans: vi.fn() }));
const renewPausedPlan = billing.renewPausedPlan as ReturnType<typeof vi.fn>;
const fetchBillingPlans = billing.fetchBillingPlans as ReturnType<typeof vi.fn>;

const KES1300 = {
  amount_minor: 130000,
  currency: 'KES',
  display: 'KES 1,300',
  methods: ['mobile_money'],
};
const USD10 = { amount_minor: 1000, currency: 'USD', display: 'US$10', methods: ['card'] };
const pricedStarter = (price: typeof USD10) => ({
  country: 'UG',
  currency: price.currency,
  route: 'CHECKOUT',
  plans: [
    {
      id: 'starter',
      name: 'Starter',
      description: '',
      interval: 'month',
      amount: 10,
      currency: 'USD',
      usd_cents: 1000,
      price,
      prices: [KES1300, USD10],
    },
  ],
});

beforeEach(() => {
  vi.clearAllMocks();
  resetBillingPlansCache();
  startCheckout.mockResolvedValue({});
  fetchBillingPlans.mockRejectedValue(new Error('offline'));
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

  it('local default: card in USD is a quiet second option that asks for USD', async () => {
    fetchBillingPlans.mockResolvedValue(pricedStarter(KES1300));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    expect(await screen.findByTestId('subscribe-now')).toHaveTextContent('Subscribe for KES 1,300');
    const card = await screen.findByTestId('subscribe-card-usd');
    expect(card).toHaveTextContent('Pay by card (USD)');
    expect(card.parentElement).toHaveTextContent('US$10/month');
    expect(card.tagName).toBe('BUTTON');
    expect(card).not.toHaveClass('btn-primary');
    fireEvent.click(card);
    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter', currency: 'USD' })
    );
    fireEvent.click(screen.getByTestId('subscribe-now'));
    expect(startCheckout).toHaveBeenCalledTimes(1);
  });

  it('USD default: no second card option', async () => {
    fetchBillingPlans.mockResolvedValue(pricedStarter(USD10));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    await waitFor(() =>
      expect(screen.getByTestId('subscribe-now')).toHaveTextContent('Subscribe for US$10')
    );
    expect(screen.queryByTestId('subscribe-card-usd')).toBeNull();
  });
});
