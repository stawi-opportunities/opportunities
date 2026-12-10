import { describe, expect, it } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { ADMIN_PANEL_CLOSED, useLocationHash } from './events';

describe('useLocationHash', () => {
  it('follows hashchange and the admin panel closing', () => {
    history.replaceState(null, '', '/dashboard/#stawi-admin/payments');
    const { result } = renderHook(() => useLocationHash());
    expect(result.current).toBe('#stawi-admin/payments');

    // The panel drops its hash with replaceState: no hashchange.
    history.replaceState(null, '', '/dashboard/');
    expect(result.current).toBe('#stawi-admin/payments');
    act(() => {
      window.dispatchEvent(new Event(ADMIN_PANEL_CLOSED));
    });
    expect(result.current).toBe('');

    history.replaceState(null, '', '/dashboard/#saved');
    act(() => {
      window.dispatchEvent(new HashChangeEvent('hashchange'));
    });
    expect(result.current).toBe('#saved');
  });
});
