import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { clearSignedOut, markSignedOut, wasSignedOut } from '@/auth/signedOut';

const login = vi.fn(async () => undefined);
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({ ready: true, hasSession: false, login }),
}));

import LoginRedirect from '../LoginRedirect';

describe('/login/ after an intentional logout', () => {
  beforeEach(() => {
    sessionStorage.clear();
    clearSignedOut();
    login.mockClear();
  });
  afterEach(() => {
    sessionStorage.clear();
  });

  it('asks before starting sign-in instead of silently returning the same account', async () => {
    markSignedOut();
    render(<LoginRedirect />);
    expect(screen.getByText('You have been signed out')).toBeTruthy();
    expect(login).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await waitFor(() => expect(login).toHaveBeenCalledTimes(1));
    // The marker stays set until the callback stores the new session, so
    // AuthProvider.login forces prompt=login instead of ensureAuthenticated.
    expect(wasSignedOut()).toBe(true);
  });

  it('starts sign-in automatically for an anonymous visitor', async () => {
    render(<LoginRedirect />);
    await waitFor(() => expect(login).toHaveBeenCalledTimes(1));
    expect(wasSignedOut()).toBe(false);
  });
});
