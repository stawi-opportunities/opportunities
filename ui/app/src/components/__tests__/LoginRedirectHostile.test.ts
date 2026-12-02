import { afterEach, describe, expect, it, vi } from 'vitest';
import { loginDestination } from '../LoginRedirect';
import { startLoginReturningTo } from '@/auth/startLogin';

describe('/login/?next= never leaves the site', () => {
  it.each(['/.//evil.com', '/%2e//evil.com', '/a/..//evil.com', '/./\\evil.com'])(
    'next=%s falls back to the dashboard',
    (next) => {
      expect(loginDestination(`?next=${encodeURIComponent(next)}`)).toBe('/dashboard/');
    }
  );
});

describe('startLoginReturningTo', () => {
  afterEach(() => vi.restoreAllMocks());

  it('still starts sign-in when the return path cannot be set (no uncaught SecurityError)', async () => {
    vi.spyOn(window.history, 'replaceState').mockImplementationOnce(() => {
      throw new DOMException('cross-origin', 'SecurityError');
    });
    const login = vi.fn().mockResolvedValue(undefined);
    const res = await startLoginReturningTo(login, '//evil.com');
    expect(login).toHaveBeenCalledTimes(1);
    expect(res.ok).toBe(true);
  });
});
