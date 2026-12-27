// The intentional-logout marker and the /login auto-start decision.

import { beforeEach, describe, expect, it } from 'vitest';

import { clearSignedOut, markSignedOut, shouldAutoStartLogin, wasSignedOut } from './signedOut';

describe('signedOut marker', () => {
  beforeEach(() => {
    sessionStorage.clear();
    clearSignedOut();
  });

  it('remembers an intentional logout until cleared', () => {
    expect(wasSignedOut()).toBe(false);
    markSignedOut();
    expect(wasSignedOut()).toBe(true);
    clearSignedOut();
    expect(wasSignedOut()).toBe(false);
  });
});

describe('shouldAutoStartLogin', () => {
  const base = { ready: true, hasSession: false, askFirst: false, started: false };

  it('starts the flow when ready, signed out and not asked first', () => {
    expect(shouldAutoStartLogin(base)).toBe(true);
  });

  it('never starts before ready or twice', () => {
    expect(shouldAutoStartLogin({ ...base, ready: false })).toBe(false);
    expect(shouldAutoStartLogin({ ...base, started: true })).toBe(false);
  });

  it('does not start with a session or after an intentional logout', () => {
    expect(shouldAutoStartLogin({ ...base, hasSession: true })).toBe(false);
    expect(shouldAutoStartLogin({ ...base, askFirst: true })).toBe(false);
  });
});
