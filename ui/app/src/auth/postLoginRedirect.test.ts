import { describe, expect, it } from 'vitest';
import {
  isCheckoutReturnPath,
  isContentReturnPath,
  resolvePostLoginPath,
  sanitizeReturnTo,
} from './postLoginRedirect';
import { resolveUserStage } from '@/utils/userStage';

describe('sanitizeReturnTo', () => {
  it('defaults empty / invalid to /', () => {
    expect(sanitizeReturnTo('')).toBe('/');
    expect(sanitizeReturnTo(null)).toBe('/');
    expect(sanitizeReturnTo('https://evil.com/phish')).toBe('/');
    expect(sanitizeReturnTo('//evil.com')).toBe('/');
  });

  it.each([
    '/.//evil.com',
    '/%2e//evil.com',
    '/a/..//evil.com',
    '/./\\evil.com',
    '/\\evil.com',
    '/.//evil.com/path?x=1#h',
  ])('rejects %s, which normalises to another host', (raw) => {
    const out = sanitizeReturnTo(raw);
    expect(out).toBe('/');
    // Whatever it returns must resolve on this origin.
    expect(new URL(out, 'https://site.example').origin).toBe('https://site.example');
  });

  it('keeps relative paths, query, and hash', () => {
    expect(sanitizeReturnTo('/jobs/foo/')).toBe('/jobs/foo/');
    expect(sanitizeReturnTo('/onboarding/?plan=pro')).toBe('/onboarding/?plan=pro');
    expect(sanitizeReturnTo('/dashboard/#billing')).toBe('/dashboard/#billing');
  });
});

describe('isContentReturnPath', () => {
  it('recognizes opportunity detail paths', () => {
    expect(isContentReturnPath('/jobs/rust-dev/')).toBe(true);
    expect(isContentReturnPath('/jobs/rust-dev/?apply=1')).toBe(true);
    expect(isContentReturnPath('/scholarships/foo/')).toBe(true);
    expect(isContentReturnPath('/search/?q=rust')).toBe(false);
    expect(isContentReturnPath('/dashboard/')).toBe(false);
  });
});

describe('resolvePostLoginPath', () => {
  it('restores job detail for login-to-apply (any subscription)', () => {
    expect(resolvePostLoginPath('/jobs/rust-dev/?apply=1', 'none')).toBe('/jobs/rust-dev/?apply=1');
    expect(resolvePostLoginPath('/jobs/rust-dev/', 'active')).toBe('/jobs/rust-dev/');
    expect(resolvePostLoginPath('/jobs/rust-dev/?apply=1', 'active')).toBe(
      '/jobs/rust-dev/?apply=1'
    );
  });

  it('sends active users to the dashboard by default', () => {
    expect(resolvePostLoginPath('/', 'active')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/search/?q=rust', 'active')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/onboarding/?plan=pro', 'active')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/auth/callback/', 'active')).toBe('/dashboard/');
  });

  it('preserves dashboard section hash for active users', () => {
    expect(resolvePostLoginPath('/dashboard/#matches', 'active')).toBe('/dashboard/#matches');
    expect(resolvePostLoginPath('/dashboard/', 'active')).toBe('/dashboard/');
  });

  it('sends unpaid users to onboarding when not returning to content (hard paywall)', () => {
    expect(resolvePostLoginPath('/', 'none', false)).toBe('/onboarding/');
    expect(resolvePostLoginPath('/dashboard/', 'none', false)).toBe('/onboarding/');
    expect(resolvePostLoginPath('/auth/callback/', 'none', false)).toBe('/onboarding/');
  });

  it('free tier: unpaid users land on the dashboard, not the paywall', () => {
    expect(resolvePostLoginPath('/', 'none', true)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/auth/callback/', 'none', true)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/pricing/', 'cancelled', true)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/dashboard/#saved', 'cancelled', true)).toBe('/dashboard/#saved');
    // An explicit onboarding return (pricing "choose plan") is still honoured.
    expect(resolvePostLoginPath('/onboarding/?plan=managed', 'none', true)).toBe(
      '/onboarding/?plan=managed'
    );
  });

  it('defaults to the site flag (free tier on) when not told otherwise', () => {
    expect(resolvePostLoginPath('/dashboard/', 'none')).toBe('/dashboard/');
  });

  it('returns admin sign-ins to the admin SPA whatever the subscription', () => {
    expect(resolvePostLoginPath('/admin/', 'none')).toBe('/admin/');
    expect(resolvePostLoginPath('/admin/sources/abc', 'active')).toBe('/admin/sources/abc');
    expect(resolvePostLoginPath('/administrator/', 'active')).toBe('/dashboard/');
  });

  it('sends a paused plan to its dashboard (to renew it), even behind the paywall', () => {
    expect(resolvePostLoginPath('/', 'paused')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/', 'paused', false)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/', 'past_due', false)).toBe('/dashboard/');
  });

  it('sends known unpaid statuses to onboarding only (hard paywall)', () => {
    expect(resolvePostLoginPath('/dashboard/', 'cancelled', false)).toBe('/onboarding/');
    expect(resolvePostLoginPath('/dashboard/', 'canceled', false)).toBe('/onboarding/');
    expect(resolvePostLoginPath('/', 'none', false)).toBe('/onboarding/');
  });

  it('sends unknown statuses to dashboard (subscription_error shell, not onboarding thrash)', () => {
    // Must match resolveUserStage homePath — never /onboarding/ then bounce back.
    expect(resolvePostLoginPath('/', 'trial')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/', 'weird')).toBe('/dashboard/');
    expect(resolvePostLoginPath('/onboarding/', 'trial')).toBe('/dashboard/');
  });

  it('preserves onboarding plan query for unpaid users', () => {
    expect(resolvePostLoginPath('/onboarding/?plan=pro', 'none')).toBe('/onboarding/?plan=pro');
  });

  it('agrees with resolveUserStage.homePath for every common status (no thrash)', () => {
    const statuses = [
      'active',
      'paused',
      'past_due',
      'none',
      'cancelled',
      'canceled',
      'trial',
      'weird',
      'pending',
    ];
    for (const status of statuses) {
      const stage = resolveUserStage({
        authReady: true,
        hasSession: true,
        subscriptionLoading: false,
        subscriptionError: false,
        subscriptionStatus: status,
        billingReturn: false,
        profileLoading: false,
        profileReady: null,
      });
      expect(resolvePostLoginPath('/', status)).toBe(stage.homePath);
    }
  });
});

describe('resolvePostLoginPath: posting a job', () => {
  it('returns a poster to the form, never through seeker onboarding', () => {
    for (const status of ['none', 'active']) {
      expect(resolvePostLoginPath('/post-job/', status)).toBe('/post-job/');
      expect(resolvePostLoginPath('/post-job/#mine', status, true, false)).toBe('/post-job/#mine');
    }
    expect(resolvePostLoginPath('/post-jobs-elsewhere/', 'none')).not.toBe('/post-jobs-elsewhere/');
  });
});

describe('resolvePostLoginPath: admin panel links before onboarding is done', () => {
  const link = '/dashboard/#stawi-admin/payments';
  it('lets an owner or admin open the panel', () => {
    expect(resolvePostLoginPath(link, 'none', undefined, false, ['admin'])).toBe(link);
  });
  it('sends anyone else to onboarding', () => {
    expect(resolvePostLoginPath(link, 'none', undefined, false, ['member'])).toBe('/onboarding/');
  });
  it('keeps the link when the roles are unknown', () => {
    expect(resolvePostLoginPath(link, 'none', undefined, false)).toBe(link);
  });
  it('keeps a panel link on any page for its roles, onboarding done or not', () => {
    const jobs = '/jobs/?q=nurse#stawi-admin/payments';
    for (const done of [true, false]) {
      expect(resolvePostLoginPath(jobs, 'active', undefined, done, ['owner'])).toBe(jobs);
      expect(resolvePostLoginPath(jobs, 'none', undefined, done, ['internal'])).toBe(jobs);
    }
    expect(
      resolvePostLoginPath('/dashboard/#stawi-admin', 'active', undefined, true, ['admin'])
    ).toBe('/dashboard/#stawi-admin');
  });
  it('does not keep a panel link for other roles or a look-alike hash', () => {
    const jobs = '/jobs/?q=nurse#stawi-admin/payments';
    expect(resolvePostLoginPath(jobs, 'none', undefined, false, ['member'])).not.toBe(jobs);
    const odd = '/pricing/#stawi-administrator';
    expect(resolvePostLoginPath(odd, 'none', undefined, false, ['owner'])).not.toBe(odd);
  });
});

describe('isCheckoutReturnPath', () => {
  it('recognizes the pricing subscribe intent', () => {
    expect(isCheckoutReturnPath('/pricing/?plan=starter&checkout=1')).toBe(true);
    expect(isCheckoutReturnPath('/pricing/?checkout=1&plan=starter')).toBe(true);
    expect(isCheckoutReturnPath('/pricing/?plan=starter')).toBe(false);
    expect(isCheckoutReturnPath('/pricing/?checkout=1')).toBe(false);
    expect(isCheckoutReturnPath('/pricing/')).toBe(false);
    expect(isCheckoutReturnPath('/jobs/?plan=starter&checkout=1')).toBe(false);
    expect(isCheckoutReturnPath('https://evil.com/pricing/?plan=starter&checkout=1')).toBe(false);
  });

  it('survives post-login stage resolution, even before onboarding', () => {
    const intent = '/pricing/?plan=starter&checkout=1';
    expect(resolvePostLoginPath(intent, 'none')).toBe(intent);
    expect(resolvePostLoginPath(intent, 'active')).toBe(intent);
    expect(resolvePostLoginPath(intent, 'none', undefined, false)).toBe(intent);
    expect(resolvePostLoginPath(intent, 'cancelled', false, true)).toBe(intent);
  });
});
