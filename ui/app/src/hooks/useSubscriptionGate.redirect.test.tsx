import { beforeEach, describe, expect, it, vi } from 'vitest';
import { renderHook } from '@testing-library/react';
import * as nav from '@/utils/safeNavigate';
import { useSubscriptionGate } from './useSubscriptionGate';

// Auth and the subscription API are external boundaries: stubbed.
vi.mock('@/providers/AuthProvider', () => ({ useAuth: () => ({ hasSession: true, ready: true }) }));
vi.mock('@/hooks/useSubscription', () => ({
  useSubscription: () => ({
    data: { status: 'none', onboarding: { complete: false } },
    isLoading: false,
    isFetching: false,
    isPending: false,
    isError: false,
  }),
}));
vi.mock('@/utils/safeNavigate', () => ({ safeReplace: vi.fn() }));
const safeReplace = nav.safeReplace as ReturnType<typeof vi.fn>;

describe('useSubscriptionGate redirect', () => {
  beforeEach(() => vi.clearAllMocks());

  it('sends an incomplete seeker to onboarding', () => {
    renderHook(() => useSubscriptionGate());
    expect(safeReplace).toHaveBeenCalled();
  });

  it('never redirects a "pay by card" hand-back away from its checkout', () => {
    const { result } = renderHook(() => useSubscriptionGate({ suppressRedirect: true }));
    expect(safeReplace).not.toHaveBeenCalled();
    expect(result.current.allowed).toBe(false);
  });
});
