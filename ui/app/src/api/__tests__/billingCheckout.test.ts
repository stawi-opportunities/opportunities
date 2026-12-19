import { beforeEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import { createCheckout, fetchCardAlternative } from '@/api/billing';

beforeEach(() => {
  fetchMock.mockReset();
  fetchMock.mockResolvedValue({});
});

function sentBody(): Record<string, unknown> {
  const init = fetchMock.mock.calls[0]?.[1] as { body: string };
  return JSON.parse(init.body) as Record<string, unknown>;
}

describe('createCheckout', () => {
  it('sends currency when given', async () => {
    await createCheckout({ plan_id: 'starter', currency: 'USD' });
    expect(fetchMock.mock.calls[0]?.[0]).toBe('/matching/billing/checkout');
    expect(sentBody()).toMatchObject({ plan_id: 'starter', currency: 'USD' });
  });

  it('omits currency when not given (caller default)', async () => {
    await createCheckout({ plan_id: 'starter' });
    expect(sentBody()).not.toHaveProperty('currency');
  });
});

describe('fetchCardAlternative', () => {
  it('asks by ref, else by plan', async () => {
    await fetchCardAlternative({ ref: 'chk_1', plan: 'starter' });
    await fetchCardAlternative({ plan: 'starter' });
    expect(fetchMock.mock.calls[0]?.[0]).toBe('/matching/billing/checkout/alternative?ref=chk_1');
    expect(fetchMock.mock.calls[1]?.[0]).toBe(
      '/matching/billing/checkout/alternative?plan=starter'
    );
  });
});
