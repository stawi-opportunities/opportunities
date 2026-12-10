import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';

let roles: string[] = [];
let state = 'initializing';
let listener: ((s: string) => void) | undefined;
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getState: () => state,
    getRoles: async () => roles,
    onAuthStateChange: (cb: (s: string) => void) => {
      listener = cb;
      return () => {
        listener = undefined;
      };
    },
  }),
}));

import { hasAdminPanelRole, isAdminPanelHash, useTokenRoles } from './tokenRoles';

describe('admin panel helpers', () => {
  it.each([
    ['#stawi-admin', true],
    ['#stawi-admin/payments', true],
    ['stawi-admin', true],
    ['#stawi-administrator', false],
    ['#settings', false],
    ['', false],
  ])('isAdminPanelHash(%j) is %s', (hash, want) => {
    expect(isAdminPanelHash(hash)).toBe(want);
  });

  it('knows the panel roles', () => {
    expect(hasAdminPanelRole(['member', 'owner'])).toBe(true);
    expect(hasAdminPanelRole(['internal'])).toBe(true);
    expect(hasAdminPanelRole(['moderator', 'member'])).toBe(false);
  });
});

describe('useTokenRoles', () => {
  afterEach(() => {
    roles = [];
    state = 'initializing';
  });

  it('is null until the session settles, then the roles', async () => {
    roles = ['admin'];
    const { result } = renderHook(() => useTokenRoles());
    expect(result.current).toBeNull();
    state = 'authenticated';
    await act(async () => listener?.('authenticated'));
    expect(result.current).toEqual(['admin']);
    state = 'unauthenticated';
    await act(async () => listener?.('unauthenticated'));
    expect(result.current).toEqual([]);
  });
});
