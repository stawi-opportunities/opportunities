import { describe, expect, it } from 'vitest';
import { loginDestination } from '../LoginRedirect';

describe('loginDestination', () => {
  it('defaults to the dashboard', () => {
    expect(loginDestination('')).toBe('/dashboard/');
    expect(loginDestination('?next=')).toBe('/dashboard/');
  });

  it('honours a same-site next path', () => {
    expect(loginDestination('?next=%2Fjobs%2Fqa-1%2F')).toBe('/jobs/qa-1/');
    expect(loginDestination('?next=/onboarding/?plan=managed')).toBe('/onboarding/?plan=managed');
  });

  it('rejects off-site and self-referencing targets', () => {
    expect(loginDestination('?next=//evil.example/x')).toBe('/dashboard/');
    expect(loginDestination('?next=https://evil.example/')).toBe('/dashboard/');
    expect(loginDestination('?next=/login/')).toBe('/dashboard/');
  });
});
