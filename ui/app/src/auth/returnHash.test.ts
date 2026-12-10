import { beforeEach, describe, expect, it } from 'vitest';
import { rememberReturnHash, withReturnHash } from './returnHash';

describe('return hash across sign-in', () => {
  beforeEach(() => sessionStorage.clear());

  it('puts the section back on the same page, once', () => {
    rememberReturnHash('/dashboard/#saved');
    expect(withReturnHash('/dashboard/')).toBe('/dashboard/#saved');
    expect(withReturnHash('/dashboard/')).toBe('/dashboard/');
  });

  it('never moves a hash to a different page or over an existing one', () => {
    rememberReturnHash('/dashboard/#saved');
    expect(withReturnHash('/onboarding/')).toBe('/onboarding/');
    rememberReturnHash('/dashboard/#saved');
    expect(withReturnHash('/dashboard/#matches')).toBe('/dashboard/#matches');
  });

  it('keeps an admin panel section (#stawi-admin/<section>)', () => {
    rememberReturnHash('/dashboard/#stawi-admin/payments');
    expect(withReturnHash('/dashboard/')).toBe('/dashboard/#stawi-admin/payments');
  });

  it('ignores odd fragments and clears on a plain return path', () => {
    rememberReturnHash('/dashboard/#a=b&c');
    expect(withReturnHash('/dashboard/')).toBe('/dashboard/');
    rememberReturnHash('/dashboard/#saved');
    rememberReturnHash('/jobs/');
    expect(withReturnHash('/dashboard/')).toBe('/dashboard/');
  });
});
