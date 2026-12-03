// During the PR 259 rollout the backend may send either shape: access_until
// (one-month passes) or the old renews_at / next_billing / effective_date.
import { beforeEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import { fetchMeSubscription } from '@/api/profile';
import { cancelSubscription, changePlan } from '@/api/billing';
import { passEnd } from '@/api/candidates';

beforeEach(() => fetchMock.mockReset());

describe('pass end during rollout', () => {
  it('prefers access_until, falls back to the old fields', () => {
    expect(passEnd({ access_until: 'A', renews_at: 'B' })).toBe('A');
    expect(passEnd({ renews_at: 'B' })).toBe('B');
    expect(passEnd({ next_billing: 'C' })).toBe('C');
    expect(passEnd({ effective_date: 'D' })).toBe('D');
    expect(passEnd({})).toBeUndefined();
  });

  it.each([
    [{ plan: 'starter', status: 'active', access_until: '2026-12-29T00:00:00Z' }],
    [{ plan: 'starter', status: 'active', renews_at: '2026-12-29T00:00:00Z' }],
  ])('/me/subscription %j', async (body) => {
    fetchMock.mockResolvedValue(body);
    const sub = await fetchMeSubscription();
    expect(sub.access_until).toBe('2026-12-29T00:00:00Z');
    expect(sub).not.toHaveProperty('renews_at');
  });

  it('passes the subscription kind and renewal flag through, defaulting safely', async () => {
    fetchMock.mockResolvedValue({
      plan: 'starter',
      status: 'active',
      access_until: '2026-12-29T00:00:00Z',
      kind: 'subscription',
      renews: true,
    });
    expect(await fetchMeSubscription()).toMatchObject({ kind: 'subscription', renews: true });
    fetchMock.mockResolvedValue({ plan: 'starter', status: 'active', kind: 'weird' });
    expect(await fetchMeSubscription()).toMatchObject({ kind: '', renews: false });
  });

  it("passes billing's next charge date through, apart from the access end", async () => {
    fetchMock.mockResolvedValue({
      plan: 'starter',
      status: 'active',
      access_until: '2027-01-08T12:00:00Z',
      next_charge_at: '2027-01-03T12:00:00Z',
      kind: 'subscription',
      renews: true,
    });
    expect(await fetchMeSubscription()).toMatchObject({
      access_until: '2027-01-08T12:00:00Z',
      next_charge_at: '2027-01-03T12:00:00Z',
    });
    fetchMock.mockResolvedValue({ plan: 'starter', status: 'active', kind: 'pass' });
    expect((await fetchMeSubscription()).next_charge_at).toBeUndefined();
  });

  it.each([
    [
      {
        success: true,
        access_until: '2026-12-29T00:00:00Z',
        effective_date: '2026-12-29T00:00:00Z',
      },
    ],
    [{ success: true, effective_date: '2026-12-29T00:00:00Z' }],
  ])('cancel %j', async (body) => {
    fetchMock.mockResolvedValue(body);
    expect(await cancelSubscription({ reason: 'pausing' })).toEqual({
      success: true,
      access_until: '2026-12-29T00:00:00Z',
    });
  });

  it.each([
    [{ success: true, new_plan: 'managed', access_until: 'X' }],
    [{ success: true, new_plan: 'managed', next_billing: 'X' }],
  ])('change plan %j', async (body) => {
    fetchMock.mockResolvedValue(body);
    expect((await changePlan({ plan_id: 'managed' })).access_until).toBe('X');
  });
});
