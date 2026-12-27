import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { AuthRuntime } from '@stawi/auth-runtime';
import { clearSignedOut, markSignedOut, wasSignedOut } from './signedOut';
import { ensureSignedIn } from './signIn';

function fakeRuntime() {
  return {
    ensureAuthenticated: vi.fn(async () => undefined),
    forceLogin: vi.fn(async () => undefined),
  } as unknown as AuthRuntime & {
    ensureAuthenticated: ReturnType<typeof vi.fn>;
    forceLogin: ReturnType<typeof vi.fn>;
  };
}

describe('ensureSignedIn', () => {
  beforeEach(() => {
    sessionStorage.clear();
    clearSignedOut();
  });

  it('uses ordinary sign-in without a prior logout', async () => {
    const runtime = fakeRuntime();
    await ensureSignedIn(runtime);
    expect(runtime.ensureAuthenticated).toHaveBeenCalledTimes(1);
    expect(runtime.forceLogin).not.toHaveBeenCalled();
  });

  it('forces prompt=login after an intentional logout and keeps the marker until a session exists', async () => {
    const runtime = fakeRuntime();
    markSignedOut();
    await ensureSignedIn(runtime);
    expect(runtime.forceLogin).toHaveBeenCalledTimes(1);
    expect(runtime.ensureAuthenticated).not.toHaveBeenCalled();
    expect(wasSignedOut()).toBe(true);
  });

  it('keeps forcing after a cancelled attempt', async () => {
    const runtime = fakeRuntime();
    runtime.forceLogin.mockRejectedValueOnce(new Error('cancelled'));
    markSignedOut();
    await expect(ensureSignedIn(runtime)).rejects.toThrow('cancelled');
    expect(wasSignedOut()).toBe(true);
    await ensureSignedIn(runtime);
    expect(runtime.forceLogin).toHaveBeenCalledTimes(2);
    expect(runtime.ensureAuthenticated).not.toHaveBeenCalled();
  });
});
