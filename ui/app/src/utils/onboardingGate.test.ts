import { afterEach, describe, expect, it } from 'vitest';
import {
  arrivedFromCheckout,
  FIRST_MATCHES_PATH,
  isOnboardingExemptDashboardRoute,
  markOnboardingCompleted,
  onboardingComplete,
  onboardingPathFor,
  onboardingRecentlyCompleted,
} from './onboardingGate';
import { resolveUserStage } from './userStage';
import { evaluateSubscriptionAccess } from '@/hooks/useSubscriptionGate';
import { resolvePostLoginPath } from '@/auth/postLoginRedirect';
import { parseOnboardingStatus } from '@/api/profile';

afterEach(() => sessionStorage.clear());

const incomplete = { onboarding: { complete: false, missing: ['target_job_title', 'country'] } };
const complete = { onboarding: { complete: true, missing: [] } };

describe('onboarding verdict from GET /me/subscription', () => {
  it('reads the server answer; a backend without the field is unknown (never gates)', () => {
    expect(onboardingComplete(incomplete)).toBe(false);
    expect(onboardingComplete(complete)).toBe(true);
    expect(onboardingComplete({})).toBeNull();
    expect(onboardingComplete(null)).toBeNull();
    expect(onboardingComplete(undefined)).toBeNull();
  });

  it('accepts only a well-formed onboarding object', () => {
    expect(parseOnboardingStatus(undefined)).toBeUndefined();
    expect(parseOnboardingStatus('yes')).toBeUndefined();
    expect(parseOnboardingStatus({ complete: 'false' })).toBeUndefined();
    expect(parseOnboardingStatus({ complete: false, missing: ['country', 3] })).toEqual({
      complete: false,
      missing: ['country'],
    });
    expect(parseOnboardingStatus({ complete: true })).toEqual({ complete: true, missing: [] });
  });

  it('just after a successful submit, a stale "incomplete" cannot bounce the seeker back', () => {
    markOnboardingCompleted();
    expect(onboardingRecentlyCompleted()).toBe(true);
    expect(onboardingComplete(incomplete)).toBeNull();
    // …but only for a few minutes.
    expect(onboardingRecentlyCompleted(Date.now() + 11 * 60 * 1000)).toBe(false);
  });
});

describe('exempt dashboard routes', () => {
  it.each([
    ['#settings', ''],
    ['#billing', ''],
    ['#stawi-admin', ''],
    ['#stawi-admin/payments', ''],
    ['', '?tab=subscription'],
    ['', '?billing=success'],
    ['', '?billing=pending&prompt_id=x'],
    ['', '?checkout_alternative=card&checkout_ref=chk_1'],
    ['#cv', '?checkout_alternative=card&checkout_ref=chk_1'],
  ])('%s%s stays open to an incomplete seeker', (hash, search) => {
    expect(isOnboardingExemptDashboardRoute(hash, search)).toBe(true);
  });

  it.each([
    ['', ''],
    ['#matches', ''],
    ['#saved', ''],
    ['#cv', ''],
    ['#stawi-administrator', ''],
    ['#matches', '?tab=subscription'],
  ])('%s%s is gated', (hash, search) => {
    expect(isOnboardingExemptDashboardRoute(hash, search)).toBe(false);
  });
});

describe('isOnboardingExemptDashboardRoute with roles', () => {
  it('keeps the admin panel open to its roles and gates everyone else', () => {
    for (const role of ['owner', 'admin', 'internal']) {
      expect(isOnboardingExemptDashboardRoute('#stawi-admin/payments', '', [role])).toBe(true);
    }
    expect(isOnboardingExemptDashboardRoute('#stawi-admin', '', ['member'])).toBe(false);
    expect(isOnboardingExemptDashboardRoute('#stawi-admin', '', [])).toBe(false);
    // Other exemptions do not depend on roles.
    expect(isOnboardingExemptDashboardRoute('#settings', '', [])).toBe(true);
  });
});

describe('onboardingPathFor', () => {
  it('carries a real destination as ?next=, nothing for app homes', () => {
    expect(onboardingPathFor('/jobs/nurse-abc/')).toBe('/onboarding/?next=%2Fjobs%2Fnurse-abc%2F');
    expect(onboardingPathFor('/')).toBe('/onboarding/');
    expect(onboardingPathFor('/dashboard/')).toBe('/onboarding/');
    expect(onboardingPathFor(null)).toBe('/onboarding/');
  });
});

describe('user stage with the onboarding gate', () => {
  const base = {
    authReady: true,
    hasSession: true,
    subscriptionLoading: false,
    subscriptionError: false,
    billingReturn: false,
    freeTierDashboard: true,
  };

  it('new or incomplete unpaid seeker: onboarding first, even with the free tier', () => {
    const s = resolveUserStage({ ...base, subscriptionStatus: 'none', onboardingComplete: false });
    expect(s.stage).toBe('onboarding_required');
    expect(s.homePath).toBe('/onboarding/');
    expect(s.dashboardAllowed).toBe(false);
    expect(s.onboardingAllowed).toBe(true);
  });

  it('paid seeker created before onboarding existed: onboarding first, still entitled', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'active',
      onboardingComplete: false,
    });
    expect(s.stage).toBe('onboarding_required');
    expect(s.homePath).toBe('/onboarding/');
    expect(s.entitled).toBe(true);
    expect(s.onboardingAllowed).toBe(true);
  });

  it('complete seeker goes to the app; unknown keeps the previous behaviour', () => {
    for (const onboardingComplete of [true, null, undefined]) {
      const s = resolveUserStage({ ...base, subscriptionStatus: 'none', onboardingComplete });
      expect(s.homePath).toBe('/dashboard/');
      expect(s.dashboardAllowed).toBe(true);
    }
    expect(
      resolveUserStage({ ...base, subscriptionStatus: 'active', onboardingComplete: true }).stage
    ).not.toBe('onboarding_required');
  });

  it('a checkout return confirms the payment before onboarding', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'none',
      billingReturn: true,
      onboardingComplete: false,
    });
    expect(s.stage).toBe('confirming_payment');
  });

  it('a failed subscription check shows the retry shell, never onboarding', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: null,
      subscriptionError: true,
      onboardingComplete: false,
    });
    expect(s.stage).toBe('subscription_error');
  });
});

describe('dashboard gate', () => {
  const base = {
    authReady: true,
    hasSession: true,
    billingReturn: false,
    loading: false,
    error: false,
    freeTierDashboard: true,
  };

  it('incomplete: redirect to onboarding (free or paid)', () => {
    for (const status of ['none', 'active', 'paused']) {
      const a = evaluateSubscriptionAccess({ ...base, status, onboardingComplete: false });
      expect(a.allowed).toBe(false);
      expect(a.shouldRedirect).toBe(true);
      expect(a.redirectPath).toBe('/onboarding/');
    }
  });

  it('incomplete on Settings / subscription: render, no redirect', () => {
    const a = evaluateSubscriptionAccess({
      ...base,
      status: 'none',
      onboardingComplete: false,
      onboardingExempt: true,
    });
    expect(a.allowed).toBe(true);
    expect(a.shouldRedirect).toBe(false);
  });

  it('complete or unknown: the app', () => {
    for (const onboardingComplete of [true, null]) {
      const a = evaluateSubscriptionAccess({ ...base, status: 'none', onboardingComplete });
      expect(a.allowed).toBe(true);
      expect(a.shouldRedirect).toBe(false);
    }
  });

  it('check failed: retry state, no redirect (no loop, no lock-out)', () => {
    const a = evaluateSubscriptionAccess({ ...base, status: undefined, error: true });
    expect(a.error).toBe(true);
    expect(a.shouldRedirect).toBe(false);
  });
});

describe('post-login destination with the onboarding gate', () => {
  it('incomplete seeker → onboarding, whatever they signed in from', () => {
    for (const status of ['none', 'active']) {
      expect(resolvePostLoginPath('/', status, true, false)).toBe('/onboarding/');
      expect(resolvePostLoginPath('/dashboard/', status, true, false)).toBe('/onboarding/');
      expect(resolvePostLoginPath('/search/?q=x', status, true, false)).toBe('/onboarding/');
    }
  });

  it('signing in to apply: onboarding first, then back to the job', () => {
    expect(resolvePostLoginPath('/jobs/nurse-abc/?apply=1', 'none', true, false)).toBe(
      '/onboarding/?next=%2Fjobs%2Fnurse-abc%2F%3Fapply%3D1'
    );
  });

  it('settings, subscription and admin stay reachable', () => {
    expect(resolvePostLoginPath('/dashboard/#settings', 'none', true, false)).toBe(
      '/dashboard/#settings'
    );
    expect(resolvePostLoginPath('/dashboard/?tab=subscription', 'none', true, false)).toBe(
      '/dashboard/?tab=subscription'
    );
    expect(resolvePostLoginPath('/admin/crawl', 'none', true, false)).toBe('/admin/crawl');
  });

  it('complete or unknown: unchanged', () => {
    expect(resolvePostLoginPath('/', 'none', true, true)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/', 'none', true, null)).toBe('/dashboard/');
    expect(resolvePostLoginPath('/jobs/a/', 'none', true, true)).toBe('/jobs/a/');
  });

  it('first matches path opens the shortlist with the welcome note', () => {
    expect(FIRST_MATCHES_PATH).toBe('/dashboard/?welcome=1#matches');
  });
});

describe('arrivedFromCheckout', () => {
  it('keeps a returning buyer on the dashboard after the checkout query is gone', () => {
    sessionStorage.clear();
    expect(arrivedFromCheckout('')).toBe(false);
    expect(arrivedFromCheckout('?session=R&status=cancelled')).toBe(false);
    expect(arrivedFromCheckout('?session=R&status=completed')).toBe(true);
    expect(arrivedFromCheckout('')).toBe(true);
    sessionStorage.clear();
    expect(arrivedFromCheckout('?billing=success')).toBe(true);
    sessionStorage.clear();
  });
});
