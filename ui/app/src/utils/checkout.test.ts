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
      price: { amount_minor: 142900, currency: 'KES', display: 'KES 1,429' },
      prices: [
        { amount_minor: 142900, currency: 'KES', display: 'KES 1,429' },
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
    createCheckout.mockResolvedValueOnce(started(142900, 'KES'));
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
    await expect(start({ plan_id: 'starter' })).rejects.toThrow(/US\$11, not the KES 1,429/);
    expect(assign).not.toHaveBeenCalled();
  });
});
