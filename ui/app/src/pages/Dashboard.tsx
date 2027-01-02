import { useEffect, useState, useCallback } from 'react';
import { ReviewPostsLink } from '@/components/dashboard/ReviewPostsLink';
import { hasAdminPanelRole, isAdminPanelHash, useTokenRoles } from '@/auth/tokenRoles';
import { useLocationHash } from '@/admin/events';
import { useAuth } from '@/providers/AuthProvider';
import { useSubscription } from '@/hooks/useSubscription';
import { normalizePlan } from '@/utils/plans';
import { Button } from '@/components/ui/Button';
import { DashboardHeader } from '@/components/dashboard/DashboardHeader';
import { AgentCard } from '@/components/dashboard/AgentCard';
import { BillingPanel } from '@/components/dashboard/BillingPanel';
import { SavedJobsPanel } from '@/components/dashboard/SavedJobsPanel';
import { ApplicationsPanel } from '@/components/dashboard/ApplicationsPanel';
import { CompletePaymentPanel } from '@/components/dashboard/CompletePaymentPanel';
import { OnHoldPanel } from '@/components/dashboard/OnHoldPanel';
import { PendingCheckoutPoller } from '@/components/dashboard/PendingCheckoutPoller';
import { ReportPurchaseNotice } from '@/components/dashboard/ReportPurchaseNotice';
import { ManagedNextSteps } from '@/components/dashboard/ManagedNextSteps';
import {
  CardAlternativeHandoff,
  readCardAlternative,
} from '@/components/dashboard/CardAlternativeHandoff';
import { MatchesPanel } from '@/components/dashboard/MatchesPanel';
import { FreeDashboard } from '@/components/dashboard/FreeDashboard';
import { CVPanel } from '@/components/dashboard/CVPanel';
import {
  DashboardNav,
  PANEL_ID,
  tabId,
  type CanonicalSection,
  type SectionId,
} from '@/components/dashboard/DashboardNav';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { tierAccess } from '@/utils/freeTier';
import { Spinner } from '@/components/ui/Spinner';
import { ErrorState } from '@/components/ui/States';
import { CancelSubscriptionModal } from '@/components/dashboard/CancelSubscriptionModal';
import { SettingsPage, type SettingsTab } from '@/components/settings/SettingsPage';
import { ErrorBoundary } from '@/components/common/ErrorBoundary';
import { PreferenceChatHost } from '@/components/preference-chat';
import { useI18n } from '@/i18n/I18nProvider';
import { useDocumentTitle } from '@/hooks/useDocumentTitle';
import { useMatchingProfileGate } from '@/hooks/useMatchingProfileGate';
import { useSubscriptionGate } from '@/hooks/useSubscriptionGate';
import { useUserContext } from '@/hooks/useUserContext';
import { useRenewLink } from '@/hooks/useRenewLink';
import { WhatsAppCard } from '@/components/whatsapp/WhatsAppJoin';
import { UserStageBanner } from '@/components/UserStageBanner';
import { BRAND } from '@design/brand';
import { arrivedFromCheckout, onboardingComplete } from '@/utils/onboardingGate';
import {
  isPaidSubscriptionStatus,
  isPausedSubscriptionStatus,
  isSuspendedSubscriptionStatus,
} from '@/utils/userStage';

/**
 * Map legacy hashes and query to canonical section + optional settings tab.
 * The hash wins: ?tab=subscription (from emails) only applies when the hash
 * does not name another section, so it can never trap the user in Settings.
 */
export function resolveRoute(
  hashIn = window.location.hash,
  search = window.location.search
): { section: SectionId; settingsTab?: SettingsTab } {
  const hash = hashIn.replace('#', '').split('?')[0] ?? '';
  const params = new URLSearchParams(search);

  if (
    hash === 'billing' ||
    (params.get('tab') === 'subscription' && (!hash || hash === 'settings'))
  ) {
    return { section: 'settings', settingsTab: 'subscription' };
  }
  if (
    (params.get('email') === 'connected' || params.get('tab') === 'email') &&
    (!hash || hash === 'settings')
  ) {
    return { section: 'settings', settingsTab: 'email' };
  }
  if (
    (hash === 'privacy' || params.get('tab') === 'privacy') &&
    (!hash || hash === 'settings' || hash === 'privacy')
  ) {
    return { section: 'settings', settingsTab: 'privacy' };
  }
  if (hash === 'tools' || hash === 'preferences') {
    return { section: 'cv' };
  }
  if (hash === 'feed' || hash === 'overview' || !hash) {
    return { section: 'matches' };
  }
  const valid: SectionId[] = ['matches', 'cv', 'saved', 'applications', 'settings'];
  if (valid.includes(hash as SectionId)) {
    return { section: hash as SectionId };
  }
  return { section: 'matches' };
}

export default function Dashboard() {
  const { hasSession, ready, login } = useAuth();
  const { t } = useI18n();
  const initial =
    typeof window !== 'undefined' ? resolveRoute() : { section: 'matches' as SectionId };
  const [activeSection, setActiveSection] = useState<SectionId>(initial.section);
  const [settingsTab, setSettingsTab] = useState<SettingsTab | undefined>(initial.settingsTab);
  const [showCancel, setShowCancel] = useState(false);
  const wide = useMediaQuery('(min-width: 1024px)');

  const subQ = useSubscription();
  // Renew links from reminder emails (?renew=<plan>) and the "Buy next month" button
  // (legacy passes only; a monthly subscriber is never sent to a second checkout).
  const renewal = useRenewLink(subQ.data);
  // Subscription first: never paint product UI or load profile until allowed.
  // Onboarding minimum (server verdict) gates everything but Settings and
  // the subscription tab, which an incomplete seeker may still open.
  // The admin settings panel (#stawi-admin…) opens over the dashboard for
  // its roles, onboarding or not; while the roles load, it is not gated.
  const tokenRoles = useTokenRoles();
  // The hash in state, so closing the panel (which drops the hash without a
  // hashchange) re-runs the gate: an owner who has not finished onboarding
  // is then sent on to it.
  const locationHash = useLocationHash();
  const adminPanelLink =
    isAdminPanelHash(locationHash) && (tokenRoles === null || hasAdminPanelRole(tokenRoles));
  // A "pay by card instead" hand-back from the hosted checkout opens the
  // card checkout from here, onboarding or not (read once: the handler
  // drops it from the URL).
  const [cardHandBack] = useState(
    () => typeof window !== 'undefined' && readCardAlternative(window.location.search) !== null
  );
  // Back from paying: stay here whatever onboarding lacks (the page asks for it).
  const [fromCheckout] = useState(() => typeof window !== 'undefined' && arrivedFromCheckout());
  const subscriptionGate = useSubscriptionGate({
    onboardingExempt:
      activeSection === 'settings' || adminPanelLink || cardHandBack || fromCheckout,
  });
  const profileGate = useMatchingProfileGate({ enabled: subscriptionGate.allowed });
  // Full journey stage (subscription + readiness) for banners / data attributes.
  const userCtx = useUserContext({ loadProfile: subscriptionGate.allowed });

  const sectionLabels: Record<string, string> = {
    matches: t('nav.shortlist'),
    cv: t('nav.cvPreferences'),
    saved: t('nav.saved'),
    applications: t('nav.applications'),
    settings: t('nav.settings'),
  };
  useDocumentTitle(`${sectionLabels[activeSection] ?? t('nav.dashboard')} · ${BRAND.name}`);

  useEffect(() => {
    const onHashChange = () => {
      const r = resolveRoute();
      setActiveSection(r.section);
      setSettingsTab(r.settingsTab);
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  const navigate = (id: SectionId) => {
    // Canonicalize legacy ids if anything still routes them.
    let next: SectionId = id;
    if (id === 'tools' || id === 'preferences') next = 'cv';
    if (id === 'billing') next = 'settings';
    if (id === 'feed' || id === 'overview') next = 'matches';

    if (next === 'settings' && id === 'billing') {
      setSettingsTab('subscription');
    } else if (next !== 'settings') {
      setSettingsTab(undefined);
    }
    // Drop a one-off ?tab= (email link) or ?welcome= (end of onboarding)
    // once the user moves on.
    const params = new URLSearchParams(window.location.search);
    if (params.has('tab') || params.has('welcome')) {
      const url = new URL(window.location.href);
      url.searchParams.delete('tab');
      url.searchParams.delete('welcome');
      window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
    }
    window.location.hash = next;
    setActiveSection(next);
  };

  // The modal stays open on its success step (what happens next); it closes itself.
  const handleCancelSuccess = useCallback(() => {
    subQ.refetch();
  }, [subQ]);

  if (!ready) return <Skeleton />;
  if (!hasSession) return <SignedOut onSignIn={login} />;
  // Product UI only after billing entitlement is active (GET /me/subscription).
  if (!subscriptionGate.allowed) {
    if (subscriptionGate.confirmingPayment) {
      return <PaymentConfirmingShell />;
    }
    if (subscriptionGate.error) {
      return (
        <SubscriptionVerifyError
          onRetry={() => {
            void subQ.refetch();
          }}
        />
      );
    }
    return <ProfileGateSkeleton />;
  }

  // Wait only for profile readiness fetch — incomplete profiles stay here
  // (CV hub). Never redirect paid users back to onboarding (redirect loop).
  if (profileGate.checking) {
    return <ProfileGateSkeleton />;
  }

  const sub = subQ.data;
  const plan = normalizePlan(sub?.plan ?? null);
  const isActive = isPaidSubscriptionStatus(sub?.status);
  // A paused monthly plan keeps its billing panel (with "Renew"); its
  // shortlist is the free one until it is renewed.
  const isPausedPlan = isPausedSubscriptionStatus(sub?.status) && sub?.kind === 'subscription';
  const subscription = sub?.status ?? 'none';
  // A plan on hold during a card dispute: no checkout (it would be
  // refused), only the explanation and "Cancel renewal".
  const isOnHold = isSuspendedSubscriptionStatus(sub?.status);
  const subscriptionPanel = isOnHold ? (
    <OnHoldPanel
      renews={sub?.renews}
      nextChargeAt={sub?.next_charge_at}
      onOpenCancel={() => setShowCancel(true)}
    />
  ) : (isActive || isPausedPlan) && plan ? (
    <BillingPanel
      plan={plan}
      accessUntil={sub?.access_until}
      cancelAtPeriodEnd={sub?.cancel_at_period_end}
      kind={sub?.kind}
      renews={sub?.renews}
      nextChargeAt={sub?.next_charge_at}
      pausedSince={sub?.paused_since}
      status={sub?.status}
      renewState={renewal.state}
      onRenew={(p) => void renewal.renew(p)}
      onRestored={() => void subQ.refetch()}
      onOpenCancel={() => setShowCancel(true)}
      t={t}
    />
  ) : (
    <CompletePaymentPanel plan={plan} status={subscription} />
  );

  const tier = tierAccess(sub?.status);
  const welcome =
    typeof window !== 'undefined' &&
    new URLSearchParams(window.location.search).get('welcome') === '1';
  const onboardingIncomplete = onboardingComplete(sub) === false;
  const unpaidStage =
    userCtx.stage === 'onboarding_paywall' || userCtx.stage === 'onboarding_intake';
  const section = activeSection as CanonicalSection;
  const nav = (
    <DashboardNav
      active={section}
      onNavigate={navigate}
      orientation={wide ? 'vertical' : 'horizontal'}
      // With a free shortlist configured, free seekers see the same count
      // (capped by the server to visible + locked preview).
      badges={{
        matches: tier.paid || tier.limits.visibleMatches > 0 ? sub?.queued_matches : undefined,
      }}
    />
  );
  // #billing resolves to Settings → Subscription (see resolveRoute), so the
  // hashchange that follows keeps the subscription tab instead of resetting it.
  const goToPlans = () => {
    setActiveSection('settings');
    setSettingsTab('subscription');
    window.location.hash = 'billing';
  };

  return (
    <PreferenceChatHost>
      <div className="container-page py-6 sm:py-10" data-user-stage={userCtx.stage}>
        <DashboardHeader
          plan={plan}
          status={subscription}
          stageLabel={unpaidStage ? undefined : userCtx.label}
          stageId={userCtx.stage}
        />
        {/* Free users already see one calm plan note on the shortlist; the
            onboarding-stage banner would repeat it. */}
        {!unpaidStage && (
          <div className="mt-4 empty:hidden">
            <UserStageBanner stage={userCtx} />
          </div>
        )}
        {onboardingIncomplete && (
          <p className="callout-warn mt-4" role="status" data-testid="finish-onboarding">
            {t('dash.finishOnboarding')}{' '}
            <a href="/onboarding/" className="link font-semibold">
              {t('dash.finishOnboardingLink')}
            </a>
          </p>
        )}
        <PendingCheckoutPoller />
        <ReportPurchaseNotice />
        <CardAlternativeHandoff />
        {/* Renew link for someone without an active plan: the billing panel
            is not shown to them, so say what is happening here. */}
        {!isActive && renewal.state.kind === 'starting' && (
          <p className="callout mt-4" role="status" data-testid="renew-status">
            {t('dash.renewOpeningCheckout')}
          </p>
        )}
        {!isActive && renewal.state.kind === 'error' && (
          <p className="callout-warn mt-4" role="alert" data-testid="renew-status">
            {renewal.state.message}{' '}
            <button
              type="button"
              className="link"
              onClick={() => {
                if (renewal.state.kind === 'error') void renewal.renew(renewal.state.plan);
              }}
            >
              {t('cta.tryAgain')}
            </button>
          </p>
        )}
        <div className="mt-6 grid gap-6 lg:grid-cols-[15rem_minmax(0,1fr)] lg:gap-10">
          <nav
            aria-label="Dashboard sections"
            className="min-w-0 lg:sticky lg:top-28 lg:self-start"
          >
            {nav}
            <ReviewPostsLink />
          </nav>
          <section
            id={PANEL_ID}
            role="tabpanel"
            aria-labelledby={tabId(section)}
            className="min-w-0"
          >
            {activeSection === 'matches' && (
              <ErrorBoundary>
                {plan === 'managed' && isActive && (
                  <ManagedNextSteps onOpenCV={() => navigate('cv')} />
                )}
                {plan === 'managed' && sub?.agent?.email && <AgentCard agent={sub.agent} />}
                {!tier.paid && tier.limits.visibleMatches <= 0 ? (
                  <FreeDashboard tier={tier} welcome={welcome} onComparePlans={goToPlans} />
                ) : (
                  <MatchesPanel
                    plan={plan ?? 'starter'}
                    freeProof={!isActive}
                    tier={tier}
                    queued={sub?.queued_matches ?? null}
                    delivered={sub?.delivered_this_week ?? null}
                    subQueryError={subQ.isError}
                    subLoading={subQ.isLoading && sub == null}
                    // Matches is match-only: CV upload probes only when no CV.
                    // Preference gaps (salary, countries) stay on the CV hub.
                    // A target role is enough to match on (seekers without a
                    // CV); the server's onboarding verdict says one is set.
                    cvPresent={
                      sub?.onboarding?.complete === true ||
                      (userCtx.readiness?.matchCapable ?? true)
                    }
                    welcome={welcome}
                    preferenceMissing={userCtx.readiness?.preferenceMissing ?? []}
                    onUpgrade={goToPlans}
                  />
                )}
                {/* Below the matches, so it never competes with the main task. */}
                <WhatsAppCard />
              </ErrorBoundary>
            )}
            {activeSection === 'cv' && (
              <ErrorBoundary>
                <CVPanel />
              </ErrorBoundary>
            )}
            {activeSection === 'saved' && (
              <ErrorBoundary>
                <SavedJobsPanel tier={tier} onUpgrade={goToPlans} />
              </ErrorBoundary>
            )}
            {activeSection === 'applications' && (
              <ErrorBoundary>
                <ApplicationsPanel />
              </ErrorBoundary>
            )}
            {activeSection === 'settings' && (
              <ErrorBoundary>
                <SettingsPage
                  t={t}
                  subscriptionPanel={subscriptionPanel}
                  initialTab={settingsTab ?? 'notifications'}
                />
              </ErrorBoundary>
            )}
          </section>
        </div>
        {showCancel && (
          <CancelSubscriptionModal
            onClose={() => setShowCancel(false)}
            t={t}
            onSuccess={handleCancelSuccess}
            accessUntil={sub?.access_until}
            kind={sub?.kind}
          />
        )}
      </div>
    </PreferenceChatHost>
  );
}

function SignedOut({ onSignIn }: { onSignIn: () => Promise<void> }) {
  const { t } = useI18n();
  return (
    <div className="container-narrow py-16 sm:py-24">
      <div className="well mx-auto max-w-md text-center">
        <h1 className="text-3xl">{t('dash.signInShortlistTitle')}</h1>
        <p className="mt-3 text-secondary">{t('dash.signInShortlistHint')}</p>
        <Button className="mt-6" size="lg" onClick={() => void onSignIn()}>
          {t('nav.signIn')}
        </Button>
      </div>
    </div>
  );
}

function Skeleton() {
  const { t } = useI18n();
  return (
    <div className="container-page py-10" aria-busy="true" aria-label={t('dash.loadingDashboard')}>
      <div className="skeleton h-9 w-56" />
      <div className="mt-8 grid gap-6 lg:grid-cols-[15rem_1fr]">
        <div className="skeleton h-12 lg:h-64" />
        <div className="skeleton h-72" />
      </div>
    </div>
  );
}

function ProfileGateSkeleton() {
  const { t } = useI18n();
  return (
    <div className="container-narrow flex flex-col items-center py-20 text-center" role="status">
      <Spinner size={28} />
      <p className="mt-4 font-semibold">{t('dash.openingDashboard')}</p>
    </div>
  );
}

/** Checkout return only: polls billing until /me/subscription is active. */
function PaymentConfirmingShell() {
  const { t } = useI18n();
  return (
    <div className="container-narrow py-16 text-center" data-user-stage="confirming_payment">
      <div className="mx-auto max-w-md">
        <Spinner size={36} className="mx-auto" />
        <h1 className="mt-6 text-3xl">{t('dash.confirmPaymentTitle')}</h1>
        <p className="mt-3 text-secondary">{t('dash.confirmPaymentBody')}</p>
        <div className="mt-6 text-left">
          <PendingCheckoutPoller />
          <ReportPurchaseNotice />
        </div>
        <p className="mt-8 text-sm">
          <a href="/onboarding/" className="link">
            {t('dash.backToSetup')}
          </a>
        </p>
      </div>
    </div>
  );
}

function SubscriptionVerifyError({ onRetry }: { onRetry: () => void }) {
  const { t } = useI18n();
  return (
    <div className="container-narrow py-16">
      <ErrorState
        className="mx-auto max-w-md"
        title={t('dash.planCheckFailed')}
        action={
          <>
            <Button onClick={onRetry}>{t('cta.tryAgain')}</Button>
            <Button as="a" href="/jobs/" variant="secondary">
              {t('dash.browseJobs')}
            </Button>
          </>
        }
      >
        {t('dash.planCheckFailedBody')}
      </ErrorState>
    </div>
  );
}
