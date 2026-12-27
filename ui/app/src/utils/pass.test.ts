import { describe, expect, it } from 'vitest';
import { isSubscription, passDate, renewalOpen, renewPlanFrom, withoutRenew } from './pass';

const NOW = Date.parse('2026-12-01T12:00:00Z');
const inDays = (d: number) => new Date(NOW + d * 86_400_000).toISOString();

describe('one-month pass helpers', () => {
  it.each([
    [inDays(20), false],
    [inDays(7.5), false],
    [inDays(7), true],
    [inDays(1), true],
    [inDays(-3), true],
    [undefined, true],
    ['garbage', true],
  ])('renewalOpen(%s) = %s', (until, open) => expect(renewalOpen(until, NOW)).toBe(open));

  it("shows the UTC date of the pass end, whatever the reader's zone", () => {
    // 23:30 UTC on the 28th is already the 29th in Nairobi.
    expect(passDate('2026-12-28T23:30:00Z')).toMatch(/28/);
  });

  it('formats the pass end, or nothing', () => {
    expect(passDate('2026-12-29T00:00:00Z')).toMatch(/2026/);
    expect(passDate('nope')).toBe('');
    expect(passDate(undefined)).toBe('');
  });

  it('reads and strips the renew link', () => {
    expect(renewPlanFrom('?renew=starter')).toBe('starter');
    expect(renewPlanFrom('?renew=managed')).toBe('managed');
    // The retired Pro plan renews as Managed, which replaced it.
    expect(renewPlanFrom('?renew=pro')).toBe('managed');
    expect(renewPlanFrom('?renew=evil')).toBeNull();
    expect(renewPlanFrom('')).toBeNull();
    expect(withoutRenew('https://x.test/dashboard/?renew=starter&tab=a#billing')).toBe(
      '/dashboard/?tab=a#billing'
    );
  });
});

describe('isSubscription', () => {
  it('is true only for a monthly billing subscription', () => {
    expect(isSubscription({ kind: 'subscription' })).toBe(true);
    expect(isSubscription({ kind: 'pass' })).toBe(false);
    expect(isSubscription({ kind: '' })).toBe(false);
    expect(isSubscription({})).toBe(false);
    expect(isSubscription(undefined)).toBe(false);
  });
});
