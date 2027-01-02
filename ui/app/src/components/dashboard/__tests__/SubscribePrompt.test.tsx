import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { SubscribePrompt } from '../SubscribePrompt';
import * as checkout from '@/utils/checkout';
import * as billing from '@/api/billing';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { tierAccess } from '@/utils/freeTier';
import { FREE_TIER } from '@design/brand';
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
  rate_id: 'r1',
};
const USD10 = { amount_minor: 1000, currency: 'USD', display: 'US$10', methods: ['card'] };
const pricedStarter = (price: typeof USD10 & { rate_id?: string }) => ({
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

const options = () =>
  Array.from(document.querySelectorAll('[data-options="subscription"] [data-plan]')).map((e) =>
    e.getAttribute('data-plan')
  );

describe('SubscribePrompt', () => {
  it('free seeker: exactly two plans, checkout for the tapped one', async () => {
    render(<SubscribePrompt tier={tierAccess('none')} welcome />);
    // The shipped free tier has a shortlist (visibleMatches >= 1).
    expect(screen.getByText('Keep getting matches like these')).toBeVisible();
    expect(screen.getByText(/You are on the free plan: your top 1 match\./)).toBeVisible();
    expect(screen.getByText(/Renews every month until you cancel/)).toBeVisible();
    expect(options()).toEqual(['starter', 'managed']);
    expect(screen.getAllByTestId('plan-price').map((e) => e.textContent)).toEqual([
      'US$11',
      'US$97',
    ]);
    fireEvent.click(screen.getByRole('button', { name: 'Subscribe to Starter: US$11 a month' }));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' }));
  });

  it('search-first copy is used only when the free shortlist is disabled', () => {
    render(
      <SubscribePrompt tier={tierAccess('none', { ...FREE_TIER, visibleMatches: 0 })} welcome />
    );
    expect(screen.getByText('Get your best matches sent to you')).toBeVisible();
    expect(screen.getByText(/On the free plan you search for jobs yourself/)).toBeVisible();
  });

  it('Managed is one tap too, and says the team will apply for them', async () => {
    render(<SubscribePrompt tier={tierAccess('none')} />);
    const managed = within(document.querySelector('[data-plan="managed"]') as HTMLElement);
    expect(managed.getByTestId('purchase-note')).toHaveTextContent(
      'Our team will use your profile and CV to apply on your behalf.'
    );
    fireEvent.click(managed.getByTestId('subscribe-managed'));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'managed' }));
    expect(startCheckout).toHaveBeenCalledTimes(1);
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
    expect(screen.queryByTestId('subscribe-starter')).toBeNull();
    fireEvent.click(screen.getByTestId('renew-paused'));
    expect(await screen.findByRole('alert')).toHaveTextContent('Approve it on your phone');
    expect(renewPausedPlan).toHaveBeenCalledOnce();
    expect(startCheckout).not.toHaveBeenCalled();
  });

  it('a failed checkout is shown, not charged, and can be retried', async () => {
    startCheckout.mockRejectedValueOnce(new Error('HTTP 502'));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    fireEvent.click(screen.getByTestId('subscribe-starter'));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      "We couldn't open checkout (HTTP 502). Check your phone or your dashboard before trying again."
    );
    fireEvent.click(screen.getByTestId('subscribe-starter'));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledTimes(2));
  });

  it.each([
    ['payment_in_progress', /approve or decline it there.*If you have paid, your plan starts/],
    ['plan_paused', /cancel it first in Settings/],
  ])('%s is explained, with no claim that nothing was charged', async (code, want) => {
    startCheckout.mockRejectedValueOnce(new Error(`API 409: {"code":"${code}"}`));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    fireEvent.click(screen.getByTestId('subscribe-starter'));
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(want);
    expect(alert).not.toHaveTextContent(/not been charged/);
  });

  it('local default: card in USD is a quiet second option that asks for USD', async () => {
    fetchBillingPlans.mockResolvedValue(pricedStarter(KES1300));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    expect(await screen.findByTestId('subscribe-starter')).toHaveAccessibleName(
      'Subscribe to Starter: KES 1,300 a month'
    );
    const card = await screen.findByTestId('subscribe-starter-card-usd');
    expect(card).toHaveTextContent('Pay by card (USD)');
    expect(card.parentElement).toHaveTextContent('US$10/month');
    expect(card.tagName).toBe('BUTTON');
    expect(card).not.toHaveClass('btn-primary');
    fireEvent.click(card);
    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter', currency: 'USD' })
    );
    fireEvent.click(screen.getByTestId('subscribe-starter'));
    expect(startCheckout).toHaveBeenCalledTimes(1);
  });

  it('USD default: no second card option', async () => {
    fetchBillingPlans.mockResolvedValue(pricedStarter(USD10));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    await waitFor(() =>
      expect(screen.getByTestId('subscribe-starter')).toHaveAccessibleName(
        'Subscribe to Starter: US$10 a month'
      )
    );
    expect(screen.queryByTestId('subscribe-starter-card-usd')).toBeNull();
  });
});
