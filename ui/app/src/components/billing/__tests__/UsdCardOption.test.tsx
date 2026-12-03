import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import * as billing from '@/api/billing';
import * as checkout from '@/utils/checkout';
import { resetBillingPlansCache } from '@/utils/localPrice';
import { SubscribePrompt } from '@/components/dashboard/SubscribePrompt';
import { CompletePaymentPanel } from '@/components/dashboard/CompletePaymentPanel';
import { UsdCardOption } from '@/components/billing/UsdCardOption';
import { tierAccess } from '@/utils/freeTier';

// Checkout and the plans endpoint are the boundaries: both stubbed.
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/billing', () => ({ fetchBillingPlans: vi.fn() }));

const usd10 = { amount_minor: 1000, currency: 'USD', display: 'US$10', methods: ['card'] };
const kes = {
  amount_minor: 130000,
  currency: 'KES',
  display: 'KES 1,300',
  methods: ['mobile_money'],
};

function plans(price: billing.BillingPrice, prices: billing.BillingPrice[]) {
  return {
    country: price.currency === 'KES' ? 'KE' : 'FR',
    currency: price.currency,
    route: 'CHECKOUT' as const,
    plans: [
      {
        id: 'starter' as const,
        name: 'Starter',
        description: '',
        interval: 'month',
        amount: 10,
        currency: 'USD',
        usd_cents: 1000,
        price,
        prices,
      },
    ],
  };
}

beforeEach(() => {
  resetBillingPlansCache();
  vi.mocked(checkout.startCheckoutAndNavigate).mockReset();
  vi.mocked(checkout.startCheckoutAndNavigate).mockResolvedValue(
    {} as Awaited<ReturnType<typeof checkout.startCheckoutAndNavigate>>
  );
});

describe('UsdCardOption', () => {
  it('renders nothing without a USD price', () => {
    const { container } = render(<UsdCardOption usd="" onClick={vi.fn()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('names the USD amount and calls back on click', () => {
    const onClick = vi.fn();
    render(<UsdCardOption usd="US$10" onClick={onClick} />);
    fireEvent.click(screen.getByRole('button', { name: 'Pay by card in USD instead (US$10)' }));
    expect(onClick).toHaveBeenCalledOnce();
  });
});

describe('seeker checkout prices', () => {
  it('a Kenyan visitor sees KES by mobile money and can pay by card in USD instead', async () => {
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(plans(kes, [kes, usd10]));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    expect(
      await screen.findByRole('button', { name: 'Subscribe for KES 1,300' })
    ).toBeInTheDocument();
    expect(screen.getByText(/Pay by mobile money\./)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Pay by card in USD instead (US$10)' }));
    await waitFor(() =>
      expect(checkout.startCheckoutAndNavigate).toHaveBeenCalledWith({
        plan_id: 'starter',
        currency: 'USD',
      })
    );
  });

  it('the main button charges the price it shows', async () => {
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(plans(kes, [kes, usd10]));
    render(<CompletePaymentPanel plan="starter" status="past_due" />);
    fireEvent.click(await screen.findByRole('button', { name: 'Pay KES 1,300/mo' }));
    await waitFor(() => expect(checkout.startCheckoutAndNavigate).toHaveBeenCalled());
    expect(vi.mocked(checkout.startCheckoutAndNavigate).mock.calls[0]![0]).toEqual({
      plan_id: 'starter',
      currency: 'KES',
    });
  });

  it('a Kenyan who prefers USD sees and is charged US$, with no USD-instead option', async () => {
    const preferred = { ...usd10, preferred: true };
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(plans(preferred, [kes, preferred]));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    fireEvent.click(await screen.findByRole('button', { name: 'Subscribe for US$10' }));
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
    await waitFor(() =>
      expect(checkout.startCheckoutAndNavigate).toHaveBeenCalledWith({
        plan_id: 'starter',
        currency: 'USD',
      })
    );
  });

  it('a French visitor sees US$ by card and no second option', async () => {
    vi.mocked(billing.fetchBillingPlans).mockResolvedValue(plans(usd10, [usd10]));
    render(<SubscribePrompt tier={tierAccess('none')} />);
    await waitFor(() => expect(billing.fetchBillingPlans).toHaveBeenCalled());
    expect(screen.getByRole('button', { name: 'Subscribe for US$10' })).toBeInTheDocument();
    expect(screen.getByText(/Pay by card\./)).toBeInTheDocument();
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
  });

  it('keeps the static US$ price when the plans API fails', async () => {
    vi.mocked(billing.fetchBillingPlans).mockRejectedValue(new Error('offline'));
    render(<CompletePaymentPanel plan="starter" status="past_due" />);
    await waitFor(() => expect(billing.fetchBillingPlans).toHaveBeenCalled());
    expect(screen.getByRole('button', { name: 'Pay US$10/mo' })).toBeInTheDocument();
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
  });
});
