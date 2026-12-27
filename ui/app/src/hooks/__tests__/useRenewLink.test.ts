import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, waitFor } from '@testing-library/react';
import * as checkout from '@/utils/checkout';
import type { MeSubscription } from '@/api/profile';
import { useRenewLink } from '../useRenewLink';

// Checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;

const DAY = 86_400_000;
const sub = (over: Partial<MeSubscription>): MeSubscription => ({
  plan: 'starter',
  status: 'active',
  queued_matches: 0,
  delivered_this_week: 0,
  ...over,
});

beforeEach(() => {
  vi.clearAllMocks();
  startCheckout.mockResolvedValue({});
  window.history.replaceState(null, '', '/dashboard/?renew=starter#billing');
});
afterEach(() => window.history.replaceState(null, '', '/'));

describe('useRenewLink', () => {
  it('an active monthly subscriber is never sent to a second checkout', async () => {
    // Even inside the last week, when a pass would be sold its next month.
    const until = new Date(Date.now() + 2 * DAY).toISOString();
    const { result } = renderHook(() =>
      useRenewLink(sub({ kind: 'subscription', renews: true, access_until: until }))
    );
    await waitFor(() =>
      expect(result.current.state).toEqual({ kind: 'subscribed', plan: 'starter' })
    );
    expect(startCheckout).not.toHaveBeenCalled();
    expect(window.location.search).toBe('');
  });

  it('a paused monthly plan is renewed from the billing panel, never bought again', async () => {
    const ended = new Date(Date.now() - 3 * DAY).toISOString();
    const { result } = renderHook(() =>
      useRenewLink(sub({ kind: 'subscription', status: 'paused', access_until: ended }))
    );
    await waitFor(() => expect(result.current.state).toEqual({ kind: 'paused', plan: 'starter' }));
    expect(startCheckout).not.toHaveBeenCalled();
    expect(window.location.search).toBe('');
  });

  it('a legacy pass in its last week opens checkout for the next month', async () => {
    const until = new Date(Date.now() + 2 * DAY).toISOString();
    renderHook(() => useRenewLink(sub({ kind: 'pass', access_until: until })));
    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' }, { priceShown: false })
    );
  });

  it('a legacy pass with weeks left is told it is too early', async () => {
    const until = new Date(Date.now() + 20 * DAY).toISOString();
    const { result } = renderHook(() => useRenewLink(sub({ access_until: until })));
    await waitFor(() => expect(result.current.state.kind).toBe('too_early'));
    expect(startCheckout).not.toHaveBeenCalled();
  });

  it('a lapsed subscriber (no longer entitled) can pay again', async () => {
    renderHook(() => useRenewLink(sub({ kind: 'subscription', status: 'cancelled' })));
    await waitFor(() =>
      expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' }, { priceShown: false })
    );
  });
});
