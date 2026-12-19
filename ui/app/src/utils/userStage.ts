/**
 * Canonical seeker journey stage.
 *
 * Once auth + subscription (+ optional profile readiness) are known, every
 * surface should use this stage — not invent local rules that disagree.
 *
 * Identity reminder:
 * - JWT sub = platform profile_id (person)
 * - candidate_id = job-seeker product row for that profile
 */

import { getConfig } from '@/utils/config';

/**
 * Free-tier dashboard access (single switch: site-params freeTierDashboard,
 * hugo.toml). When on, unpaid signed-in users may use the dashboard; the
 * paywall stays on the upgrade action. Owner decision pending.
 */
export function freeTierDashboardEnabled(): boolean {
  return getConfig().freeTierDashboard;
}

/** True when matching billing entitlement grants product access. */
export function isPaidSubscriptionStatus(status: string | undefined | null): boolean {
  return status === 'active';
}

/**
 * True for a paused monthly plan: its month ended without a renewal. The
 * free tier applies until it is renewed; the plan is kept. "past_due" is
 * what older servers sent for it.
 */
export function isPausedSubscriptionStatus(status: string | undefined | null): boolean {
  return status === 'paused' || status === 'past_due';
}

/**
 * True for a monthly plan on hold while a card dispute (chargeback) on one
 * of its payments is open. The free tier applies; the plan comes back if
 * the dispute is resolved in the payer's favour.
 */
export function isSuspendedSubscriptionStatus(status: string | undefined | null): boolean {
  return status === 'suspended';
}

/** Checkout return / recovery on the dashboard URL. */
export function isBillingReturnPath(
  search = typeof window !== 'undefined' ? window.location.search : ''
): boolean {
  try {
    const params = new URLSearchParams(search);
    const billing = params.get('billing');
    return billing === 'success' || billing === 'pending' || billing === 'failed';
  } catch {
    return false;
  }
}

/** Ordered journey stages (not all are visited by every user). */
export type UserStage =
  | 'anonymous'
  | 'loading'
  | 'subscription_error'
  | 'confirming_payment'
  | 'onboarding_required'
  | 'onboarding_intake'
  | 'onboarding_paywall'
  | 'dashboard_setup'
  | 'dashboard_ready'
  | 'dashboard_paused'
  | 'dashboard_suspended';

export type UserStageInput = {
  authReady: boolean;
  hasSession: boolean;
  /** First subscription answer still loading (no cached status). */
  subscriptionLoading: boolean;
  subscriptionError: boolean;
  subscriptionStatus: string | null | undefined;
  /** Checkout return query on dashboard (?billing=success|pending|failed). */
  billingReturn: boolean;
  /** Profile readiness still loading (only after entitled). */
  profileLoading?: boolean;
  /** True when matching profile is complete enough. null = unknown. */
  profileReady?: boolean | null;
  /** Free-tier dashboard access; defaults to the site config flag. */
  freeTierDashboard?: boolean;
  /**
   * Server onboarding verdict (GET /me/subscription onboarding.complete):
   * false sends every seeker, paid or not, to onboarding first. null or
   * undefined = unknown (older backend): no gate.
   */
  onboardingComplete?: boolean | null;
};

export type UserStageInfo = {
  stage: UserStage;
  /** Short label for chips / banners. */
  label: string;
  /** One-line explanation of what the user should do next. */
  summary: string;
  /** Stable home path for this stage (no thrash). */
  homePath: string;
  /** User may use product dashboard chrome. */
  dashboardAllowed: boolean;
  /** User is in the pre-pay funnel. */
  onboardingAllowed: boolean;
  entitled: boolean;
};

const LABELS: Record<UserStage, { label: string; summary: string; homePath: string }> = {
  anonymous: {
    label: 'Signed out',
    summary: 'Sign in to build your job-seeker profile and subscribe.',
    homePath: '/',
  },
  loading: {
    label: 'Loading…',
    summary: 'Checking your account and subscription.',
    homePath: '/',
  },
  subscription_error: {
    label: 'Account check failed',
    summary: 'We could not verify your subscription. Retry from the dashboard.',
    homePath: '/dashboard/',
  },
  confirming_payment: {
    label: 'Confirming payment',
    summary: 'Waiting for billing to activate your subscription.',
    homePath: '/dashboard/',
  },
  onboarding_required: {
    label: 'Tell us the job you want',
    summary: 'Answer a few quick questions so we can start matching you with jobs.',
    homePath: '/onboarding/',
  },
  onboarding_intake: {
    label: 'Profile setup',
    summary: 'Complete the intake chat and CV so we can match opportunities.',
    homePath: '/onboarding/',
  },
  onboarding_paywall: {
    label: 'Choose a plan',
    summary: 'Your profile is ready — subscribe to unlock matching.',
    homePath: '/onboarding/',
  },
  dashboard_setup: {
    label: 'Add your CV',
    summary: 'You are subscribed. Upload a CV under the CV tab so we can score roles.',
    homePath: '/dashboard/',
  },
  dashboard_ready: {
    label: 'Matching active',
    summary: 'Subscription ready — browse matches. Refine preferences anytime under CV.',
    homePath: '/dashboard/',
  },
  dashboard_paused: {
    label: 'Plan paused',
    summary:
      'Your plan is paused because this month was not renewed. Renew to continue: your plan is back the moment you pay.',
    homePath: '/dashboard/',
  },
  dashboard_suspended: {
    label: 'Plan on hold',
    summary:
      'Your plan is on hold because a card dispute was opened on one of its payments. It comes back if the dispute is resolved in your favour.',
    homePath: '/dashboard/',
  },
};

/**
 * Pure stage resolver. Prefer this over ad-hoc if/else across islands.
 */
export function resolveUserStage(input: UserStageInput): UserStageInfo {
  const {
    authReady,
    hasSession,
    subscriptionLoading,
    subscriptionError,
    subscriptionStatus,
    billingReturn,
    profileLoading = false,
    profileReady = null,
    freeTierDashboard = freeTierDashboardEnabled(),
    onboardingComplete = null,
  } = input;
  const pack = (stage: UserStage) =>
    packStage(stage, freeTierDashboard, isPaidSubscriptionStatus(subscriptionStatus));

  if (!authReady) {
    return pack('loading');
  }
  if (!hasSession) {
    return pack('anonymous');
  }
  if (subscriptionLoading) {
    return pack('loading');
  }
  if (subscriptionError && (subscriptionStatus == null || subscriptionStatus === '')) {
    return pack('subscription_error');
  }

  // Minimum matching information first, whatever the subscription: a seeker
  // the server reports incomplete answers onboarding before the app. A
  // checkout return still confirms the payment first.
  if (onboardingComplete === false && !billingReturn) {
    return pack('onboarding_required');
  }

  const entitled = isPaidSubscriptionStatus(subscriptionStatus);
  const unpaid =
    subscriptionStatus === 'none' ||
    subscriptionStatus === 'cancelled' ||
    subscriptionStatus === 'canceled';

  if (!entitled && billingReturn) {
    return pack('confirming_payment');
  }

  // A paused plan keeps its dashboard (free tier) with the renewal offer.
  if (isPausedSubscriptionStatus(subscriptionStatus)) {
    return pack('dashboard_paused');
  }

  // A plan on hold during a card dispute keeps its dashboard (free tier).
  if (isSuspendedSubscriptionStatus(subscriptionStatus)) {
    return pack('dashboard_suspended');
  }

  if (entitled) {
    if (profileLoading || profileReady == null) {
      // Entitled: stay on dashboard while profile loads; do not send to onboarding.
      return pack('dashboard_setup');
    }
    if (profileReady === false) {
      return pack('dashboard_setup');
    }
    return pack('dashboard_ready');
  }

  if (unpaid) {
    // Without profile signal, treat as intake (safer than paywall).
    if (profileReady === true) {
      return pack('onboarding_paywall');
    }
    return pack('onboarding_intake');
  }

  // Unknown status: do not bounce; present as loading-like error recovery.
  return pack('subscription_error');
}

function packStage(
  stage: UserStage,
  freeTierDashboard: boolean,
  paidStatus: boolean
): UserStageInfo {
  const meta = LABELS[stage];
  const required = stage === 'onboarding_required';
  const entitled =
    stage === 'dashboard_ready' || stage === 'dashboard_setup' || (required && paidStatus);
  const onboardingAllowed =
    required || stage === 'onboarding_intake' || stage === 'onboarding_paywall';
  return {
    stage,
    label: meta.label,
    summary: meta.summary,
    // Free tier (owner decision): unpaid users are never sent to the paywall;
    // their home is the dashboard (free shortlist with an upgrade prompt).
    // Onboarding stays reachable from there. A seeker who has not given the
    // onboarding minimum always starts at onboarding.
    homePath: freeTierDashboard && onboardingAllowed && !required ? '/dashboard/' : meta.homePath,
    dashboardAllowed:
      (entitled && !required) ||
      stage === 'dashboard_paused' ||
      stage === 'dashboard_suspended' ||
      stage === 'confirming_payment' ||
      stage === 'subscription_error' ||
      (freeTierDashboard && onboardingAllowed && !required),
    onboardingAllowed,
    entitled,
  };
}

/** Whether current browser path matches the stage home island. */
export function pathMatchesStageHome(pathname: string, homePath: string): boolean {
  const p = pathname.endsWith('/') ? pathname : `${pathname}/`;
  const h = homePath.endsWith('/') ? homePath : `${homePath}/`;
  if (h === '/') return p === '/';
  return p.startsWith(h);
}
