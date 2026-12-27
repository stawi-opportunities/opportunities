import { useEffect, useState } from 'react';
import { useSubscription } from '@/hooks/useSubscription';
import { useAuth } from '@/providers/AuthProvider';
import { safeReplace } from '@/utils/safeNavigate';
import { onboardingComplete } from '@/utils/onboardingGate';
import {
  freeTierDashboardEnabled,
  isBillingReturnPath,
  isPaidSubscriptionStatus,
  resolveUserStage,
} from '@/utils/userStage';

export { isBillingReturnPath, isPaidSubscriptionStatus };

export type SubscriptionAccess = {
  /** Product dashboard UI (matches, CV, settings) may render. */
  allowed: boolean;
  /** Must not paint product UI. */
  block: boolean;
  /** Subscription fetch failed with no cached status. */
  error: boolean;
  /** Unpaid and not in payment-confirm flow — send to onboarding. */
  shouldRedirect: boolean;
  /**
   * Returned from checkout (?billing=…) but /me/subscription is not active yet.
   * Stay on a confirmation shell; do not open the product dashboard.
   */
  confirmingPayment: boolean;
  /** Canonical journey stage when fully resolved from subscription alone. */
  stage?: string;
  /** Stage home path when a redirect is required (from resolveUserStage). */
  redirectPath?: string;
};

/**
 * Pure access decision for the dashboard shell — derived from resolveUserStage
 * so it cannot disagree with HomeRedirect / Onboarding / banners.
 */
export function evaluateSubscriptionAccess(input: {
  authReady: boolean;
  hasSession: boolean;
  billingReturn: boolean;
  status: string | null | undefined;
  loading: boolean;
  error: boolean;
  /** Free-tier dashboard access; defaults to the site config flag. */
  freeTierDashboard?: boolean;
  /** Server onboarding verdict; null/undefined = unknown (no gate). */
  onboardingComplete?: boolean | null;
  /**
   * The dashboard route is one an incomplete seeker may still open
   * (Settings, the subscription tab): render it instead of redirecting.
   */
  onboardingExempt?: boolean;
}): SubscriptionAccess {
  const freeTierDashboard = input.freeTierDashboard ?? freeTierDashboardEnabled();
  // Auth not ready / signed out: do not block the shell (no flash of gate UI).
  if (!input.authReady || !input.hasSession) {
    return {
      allowed: false,
      block: false,
      error: false,
      shouldRedirect: false,
      confirmingPayment: false,
      stage: !input.hasSession && input.authReady ? 'anonymous' : 'loading',
    };
  }

  const info = resolveUserStage({
    authReady: input.authReady,
    hasSession: input.hasSession,
    subscriptionLoading: input.loading,
    subscriptionError: input.error,
    subscriptionStatus: input.status,
    billingReturn: input.billingReturn,
    // Profile readiness is not required for subscription island decisions.
    profileLoading: false,
    profileReady: null,
    freeTierDashboard,
    onboardingComplete: input.onboardingComplete,
  });

  switch (info.stage) {
    case 'onboarding_required':
      if (input.onboardingExempt) {
        return {
          allowed: true,
          block: false,
          error: false,
          shouldRedirect: false,
          confirmingPayment: false,
          stage: info.stage,
          redirectPath: info.homePath,
        };
      }
      return {
        allowed: false,
        block: true,
        error: false,
        shouldRedirect: true,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'anonymous':
      return {
        allowed: false,
        block: false,
        error: false,
        shouldRedirect: false,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'loading':
      return {
        allowed: false,
        block: true,
        error: false,
        shouldRedirect: false,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'subscription_error':
      return {
        allowed: false,
        block: true,
        error: true,
        shouldRedirect: false,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'confirming_payment':
      return {
        allowed: false,
        block: true,
        error: false,
        shouldRedirect: false,
        confirmingPayment: true,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'dashboard_ready':
    case 'dashboard_setup':
    case 'dashboard_paused':
    case 'dashboard_suspended':
      return {
        allowed: true,
        block: false,
        error: false,
        shouldRedirect: false,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    case 'onboarding_intake':
    case 'onboarding_paywall':
      if (freeTierDashboard) {
        // Free tier: unpaid users get the dashboard (capped shortlist);
        // upgrading is an explicit action from there.
        return {
          allowed: true,
          block: false,
          error: false,
          shouldRedirect: false,
          confirmingPayment: false,
          stage: info.stage,
          redirectPath: info.homePath,
        };
      }
      return {
        allowed: false,
        block: true,
        error: false,
        shouldRedirect: true,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
    default:
      return {
        allowed: false,
        block: true,
        error: false,
        shouldRedirect: false,
        confirmingPayment: false,
        stage: info.stage,
        redirectPath: info.homePath,
      };
  }
}

/**
 * Dashboard product access from canonical user stage.
 * Onboarding incomplete (server verdict) or unpaid with the hard paywall →
 * onboarding once. Onboarding only sends the seeker back after the server
 * (or the just-completed marker) says complete, so the two cannot cycle.
 */
export function useSubscriptionGate(
  options: {
    onboardingExempt?: boolean;
    /** Never redirect (the page hands the payer to a checkout itself). */
    suppressRedirect?: boolean;
  } = {}
): SubscriptionAccess & { checking: boolean } {
  const { hasSession, ready: authReady } = useAuth();
  const subQ = useSubscription();
  const [redirecting, setRedirecting] = useState(false);

  const access = evaluateSubscriptionAccess({
    authReady,
    hasSession,
    billingReturn: isBillingReturnPath(),
    status: subQ.data?.status,
    loading: Boolean(subQ.data == null && (subQ.isLoading || subQ.isFetching || subQ.isPending)),
    error: Boolean(subQ.isError && subQ.data == null),
    onboardingComplete: onboardingComplete(subQ.data),
    onboardingExempt: options.onboardingExempt,
  });

  useEffect(() => {
    if (!access.shouldRedirect || redirecting || options.suppressRedirect) return;
    setRedirecting(true);
    // Always stage homePath — unpaid stages resolve to /onboarding/.
    safeReplace(access.redirectPath ?? '/onboarding/');
  }, [access.shouldRedirect, access.redirectPath, redirecting, options.suppressRedirect]);

  const block = access.block || redirecting;

  return {
    ...access,
    block,
    checking: block,
  };
}
