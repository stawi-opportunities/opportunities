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

  it('keeps a section hash that landed on the login URL (unencoded next)', () => {
    expect(loginDestination('?next=%2Fdashboard%2F', '#saved')).toBe('/dashboard/#saved');
    expect(loginDestination('', '#saved')).toBe('/dashboard/#saved');
    // next's own hash wins; odd fragments are ignored.
    expect(loginDestination('?next=%2Fdashboard%2F%23matches', '#saved')).toBe(
      '/dashboard/#matches'
    );
    expect(loginDestination('?next=%2Fdashboard%2F', '#a=b&c')).toBe('/dashboard/');
  });
});
