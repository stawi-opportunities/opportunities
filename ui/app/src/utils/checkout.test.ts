import { beforeEach, describe, expect, it, vi } from 'vitest';

const createCheckout = vi.fn();
const fetchBillingPlans = vi.fn();
vi.mock('@/api/billing', () => ({
  createCheckout: (i: unknown) => createCheckout(i),
  fetchBillingPlans: () => fetchBillingPlans(),
}));

const PAY = 'https://pay.example/c/cs_1';
const started = (amount_minor: number, currency: string) => ({
  status: 'redirect',
  redirect_url: PAY,
  prompt_id: 'p1',
  amount_minor,
  currency,
  error: '',
});
const kenya = {
  plans: [
    {
      id: 'starter',
      price: { amount_minor: 143300, currency: 'KES', display: 'KES 1,433', rate_id: 'r1' },
      prices: [
        { amount_minor: 143300, currency: 'KES', display: 'KES 1,433' },
        { amount_minor: 1100, currency: 'USD', display: 'US$11' },
      ],
    },
  ],
};

describe('startCheckoutAndNavigate charges what the page shows', () => {
  const assign = vi.fn();
  let start: typeof import('./checkout').startCheckoutAndNavigate;

  beforeEach(async () => {
    vi.clearAllMocks();
    vi.resetModules(); // the plans cache and the prices already told
    vi.stubGlobal('location', { ...window.location, assign });
    ({ startCheckoutAndNavigate: start } = await import('./checkout'));
  });

  it('opens the pay page when the amounts agree, locally and by card in USD', async () => {
    fetchBillingPlans.mockResolvedValue(kenya);
    createCheckout.mockResolvedValueOnce(started(143300, 'KES'));
    await start({ plan_id: 'starter' });
    createCheckout.mockResolvedValueOnce(started(1100, 'USD'));
    await start({ plan_id: 'starter', currency: 'USD' });
    expect(assign.mock.calls).toEqual([[PAY], [PAY]]);
  });

  // The site is live before the API release, whose prices could not be read:
  // the page shows the static US$11, the old API would charge US$10.
  it('refuses another amount with the real price, then the next tap pays it', async () => {
    fetchBillingPlans.mockRejectedValue(new Error('down'));
    createCheckout.mockResolvedValue(started(1000, 'USD'));
    await expect(start({ plan_id: 'starter' })).rejects.toThrow(
      'The price is US$10, not the US$11 shown here. To pay US$10, approve the request on your phone if there is one, or tap again.'
    );
    expect(assign).not.toHaveBeenCalled();
    await start({ plan_id: 'starter' });
    expect(assign).toHaveBeenCalledWith(PAY);
  });

  it('refuses another currency than the one shown', async () => {
    fetchBillingPlans.mockResolvedValue(kenya);
    createCheckout.mockResolvedValue(started(1100, 'USD'));
    await expect(start({ plan_id: 'starter' })).rejects.toThrow(/US\$11, not the KES 1,433/);
    expect(assign).not.toHaveBeenCalled();
  });

  it('names the currency and rate of the price on screen, and none for a card', async () => {
    fetchBillingPlans.mockResolvedValue(kenya);
    createCheckout.mockResolvedValueOnce(started(143300, 'KES'));
    await start({ plan_id: 'starter' });
    expect(createCheckout).toHaveBeenLastCalledWith({
      plan_id: 'starter',
      currency: 'KES',
      rate_id: 'r1',
    });
    createCheckout.mockResolvedValueOnce(started(1100, 'USD'));
    await start({ plan_id: 'starter', currency: 'USD' });
    expect(createCheckout).toHaveBeenLastCalledWith({ plan_id: 'starter', currency: 'USD' });
  });

  it('names no rate where the price was not on screen: the pay page shows it', async () => {
    fetchBillingPlans.mockResolvedValue(kenya);
    createCheckout.mockResolvedValueOnce(started(143300, 'KES'));
    await start({ plan_id: 'starter' }, { priceShown: false });
    expect(createCheckout).toHaveBeenLastCalledWith({ plan_id: 'starter' });
  });

  // The site is live before the API release: a fixed local price, no rate.
  it('pays by card in US dollars where the API has no day rates yet', async () => {
    const fixed = structuredClone(kenya);
    fixed.plans[0]!.price = {
      amount_minor: 142900,
      currency: 'KES',
      display: 'KES 1,429',
    } as never;
    fetchBillingPlans.mockResolvedValue(fixed);
    createCheckout.mockResolvedValue(started(1100, 'USD'));
    await start({ plan_id: 'starter' });
    await start({ plan_id: 'starter' }, { priceShown: false });
    const card = { plan_id: 'starter', currency: 'USD' };
    expect(createCheckout.mock.calls).toEqual([[card], [card]]);
    expect(assign.mock.calls).toEqual([[PAY], [PAY]]);
  });

  const refused = new Error(
    'API 409: {"detail":"price_changed: the price is now KES 1,440","price":{"amount_min'
  );
  const tomorrow = {
    plans: [
      {
        id: 'starter',
        price: { amount_minor: 144000, currency: 'KES', display: 'KES 1,440', rate_id: 'r2' },
      },
    ],
  };

  it('shows the new price when the rate is too old, and the next tap pays it', async () => {
    fetchBillingPlans.mockResolvedValueOnce(kenya).mockResolvedValue(tomorrow);
    const onPage = vi.fn();
    window.addEventListener('stawi:prices', onPage);
    createCheckout.mockRejectedValueOnce(refused);
    await expect(start({ plan_id: 'starter' })).rejects.toThrow(
      'The price is KES 1,440, not the KES 1,433 shown here. You have not been charged. To pay KES 1,440, tap again.'
    );
    expect(assign).not.toHaveBeenCalled();
    // The cards on a pricing page follow.
    expect((onPage.mock.lastCall![0] as CustomEvent).detail).toEqual(tomorrow);
    window.removeEventListener('stawi:prices', onPage);

    createCheckout.mockResolvedValueOnce(started(144000, 'KES'));
    await start({ plan_id: 'starter' });
    expect(createCheckout).toHaveBeenLastCalledWith({
      plan_id: 'starter',
      currency: 'KES',
      rate_id: 'r2',
    });
    expect(assign).toHaveBeenCalledWith(PAY);
  });

  it('says the new price even when the prices cannot be read again', async () => {
    fetchBillingPlans.mockResolvedValueOnce(kenya).mockRejectedValue(new Error('down'));
    createCheckout.mockRejectedValueOnce(refused);
    await expect(start({ plan_id: 'starter' })).rejects.toThrow(/^The price is KES 1,440,/);
    createCheckout.mockResolvedValueOnce(started(144000, 'KES'));
    await start({ plan_id: 'starter' });
    expect(assign).toHaveBeenCalledWith(PAY);
  });

  it('charges the answer a pricing page already shows', async () => {
    window.stawiPlans = Promise.resolve(kenya as never);
    createCheckout.mockResolvedValueOnce(started(143300, 'KES'));
    await start({ plan_id: 'starter' });
    expect(fetchBillingPlans).not.toHaveBeenCalled();
    expect(createCheckout.mock.lastCall![0]).toMatchObject({ rate_id: 'r1' });
  });
});
