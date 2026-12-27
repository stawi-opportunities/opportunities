import { describe, expect, it } from 'vitest';
import { pathMatchesStageHome, resolveUserStage } from './userStage';

describe('resolveUserStage', () => {
  const base = {
    authReady: true,
    hasSession: true,
    subscriptionLoading: false,
    subscriptionError: false,
    subscriptionStatus: 'none' as string | null,
    billingReturn: false,
    profileLoading: false,
    profileReady: false as boolean | null,
  };

  it('anonymous when signed out', () => {
    const s = resolveUserStage({ ...base, hasSession: false });
    expect(s.stage).toBe('anonymous');
    expect(s.homePath).toBe('/');
  });

  it('loading while auth or subscription unsettled', () => {
    expect(resolveUserStage({ ...base, authReady: false }).stage).toBe('loading');
    expect(resolveUserStage({ ...base, subscriptionLoading: true }).stage).toBe('loading');
  });

  it('onboarding_intake for unpaid incomplete (hard paywall: no dashboard)', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'none',
      profileReady: false,
      freeTierDashboard: false,
    });
    expect(s.stage).toBe('onboarding_intake');
    expect(s.homePath).toBe('/onboarding/');
    expect(s.dashboardAllowed).toBe(false);
  });

  it('free tier: unpaid users may use the dashboard and still reach onboarding', () => {
    for (const profileReady of [false, true]) {
      const s = resolveUserStage({
        ...base,
        subscriptionStatus: 'none',
        profileReady,
        freeTierDashboard: true,
      });
      expect(s.onboardingAllowed).toBe(true);
      expect(s.dashboardAllowed).toBe(true);
      expect(s.entitled).toBe(false);
    }
  });

  it('free tier: every unpaid user calls the dashboard home (never the paywall)', () => {
    for (const profileReady of [false, true, null]) {
      const st = resolveUserStage({
        ...base,
        subscriptionStatus: 'none',
        profileReady,
        freeTierDashboard: true,
      });
      expect(st.homePath).toBe('/dashboard/');
    }
    const hard = resolveUserStage({
      ...base,
      subscriptionStatus: 'none',
      profileReady: true,
      freeTierDashboard: false,
    });
    expect(hard.homePath).toBe('/onboarding/');
  });

  it('free tier changes nothing for signed-out users', () => {
    const s = resolveUserStage({ ...base, hasSession: false, freeTierDashboard: true });
    expect(s.stage).toBe('anonymous');
    expect(s.dashboardAllowed).toBe(false);
  });

  it('onboarding_paywall when unpaid but profile ready', () => {
    const s = resolveUserStage({ ...base, subscriptionStatus: 'none', profileReady: true });
    expect(s.stage).toBe('onboarding_paywall');
    expect(s.label).toMatch(/plan/i);
  });

  it('confirming_payment on billing return when not yet entitled', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'none',
      billingReturn: true,
    });
    expect(s.stage).toBe('confirming_payment');
    expect(s.homePath).toBe('/dashboard/');
  });

  it('dashboard_setup for entitled without match-capable profile (no CV)', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'active',
      profileReady: false,
    });
    expect(s.stage).toBe('dashboard_setup');
    expect(s.homePath).toBe('/dashboard/');
    expect(s.entitled).toBe(true);
    expect(s.label).toMatch(/CV/i);
    expect(s.label).not.toMatch(/Finish your CV/i);
  });

  it('dashboard_ready when entitled and match-capable (CV on file)', () => {
    // Preference gaps alone must not keep the user in dashboard_setup.
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'active',
      profileReady: true,
    });
    expect(s.stage).toBe('dashboard_ready');
    expect(s.label).toMatch(/Matching/i);
  });

  it.each(['paused', 'past_due'])('dashboard_paused when %s: dashboard, not entitled', (status) => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: status,
      profileReady: true,
      freeTierDashboard: false,
    });
    expect(s.stage).toBe('dashboard_paused');
    expect(s.entitled).toBe(false);
    expect(s.dashboardAllowed).toBe(true);
    expect(s.homePath).toBe('/dashboard/');
  });

  it('dashboard_suspended while a card dispute is open: dashboard, not entitled', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionStatus: 'suspended',
      profileReady: true,
      freeTierDashboard: false,
    });
    expect(s.stage).toBe('dashboard_suspended');
    expect(s.label).toMatch(/on hold/i);
    expect(s.entitled).toBe(false);
    expect(s.dashboardAllowed).toBe(true);
    expect(s.homePath).toBe('/dashboard/');
  });

  it('a paused plan returning from its renewal payment is confirmed first', () => {
    const s = resolveUserStage({ ...base, subscriptionStatus: 'paused', billingReturn: true });
    expect(s.stage).toBe('confirming_payment');
  });

  it('subscription_error when subscription fetch failed with no status', () => {
    const s = resolveUserStage({
      ...base,
      subscriptionError: true,
      subscriptionStatus: null,
    });
    expect(s.stage).toBe('subscription_error');
    expect(s.homePath).toBe('/dashboard/');
    expect(s.onboardingAllowed).toBe(false);
    expect(s.dashboardAllowed).toBe(true); // error shell on dashboard island
    expect(s.entitled).toBe(false);
  });

  it('subscription_error for unknown status (trial, weird) — stable dashboard home', () => {
    for (const status of ['trial', 'weird', 'pending']) {
      const s = resolveUserStage({
        ...base,
        subscriptionStatus: status,
        profileReady: null,
      });
      expect(s.stage).toBe('subscription_error');
      expect(s.homePath).toBe('/dashboard/');
      expect(s.onboardingAllowed).toBe(false);
      // Must not thrash with postLogin: same status always lands on dashboard.
    }
  });

  it('cancelled/canceled map to unpaid onboarding (not subscription_error)', () => {
    for (const status of ['cancelled', 'canceled']) {
      const s = resolveUserStage({
        ...base,
        subscriptionStatus: status,
        profileReady: false,
        freeTierDashboard: false,
      });
      expect(s.stage).toBe('onboarding_intake');
      expect(s.homePath).toBe('/onboarding/');
    }
  });
});

describe('pathMatchesStageHome', () => {
  it('matches islands', () => {
    expect(pathMatchesStageHome('/dashboard', '/dashboard/')).toBe(true);
    expect(pathMatchesStageHome('/onboarding/', '/onboarding/')).toBe(true);
    expect(pathMatchesStageHome('/dashboard/', '/onboarding/')).toBe(false);
  });
});

describe('stage labels are obvious once resolved', () => {
  const cases = [
    {
      name: 'intake',
      input: { subscriptionStatus: 'none', profileReady: false },
      stage: 'onboarding_intake',
      label: /profile setup/i,
    },
    {
      name: 'paywall',
      input: { subscriptionStatus: 'none', profileReady: true },
      stage: 'onboarding_paywall',
      label: /plan/i,
    },
    {
      name: 'setup',
      input: { subscriptionStatus: 'active', profileReady: false },
      stage: 'dashboard_setup',
      label: /cv/i,
    },
    {
      name: 'ready',
      input: { subscriptionStatus: 'active', profileReady: true },
      stage: 'dashboard_ready',
      label: /matching/i,
    },
    {
      name: 'paused',
      input: { subscriptionStatus: 'paused', profileReady: true },
      stage: 'dashboard_paused',
      label: /paused/i,
    },
    {
      name: 'suspended',
      input: { subscriptionStatus: 'suspended', profileReady: true },
      stage: 'dashboard_suspended',
      label: /on hold/i,
    },
  ] as const;

  it.each(cases)('$name has a distinct human label and stable home', ({ input, stage, label }) => {
    const s = resolveUserStage({
      authReady: true,
      hasSession: true,
      subscriptionLoading: false,
      subscriptionError: false,
      billingReturn: false,
      profileLoading: false,
      subscriptionStatus: input.subscriptionStatus,
      profileReady: input.profileReady,
    });
    expect(s.stage).toBe(stage);
    expect(s.label).toMatch(label);
    expect(s.summary.length).toBeGreaterThan(10);
    expect(s.homePath).toMatch(/^\/(onboarding|dashboard)\/$/);
  });
});
