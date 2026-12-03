import { useEffect, useMemo, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import {
  fetchMeCV,
  fetchProfileFields,
  submitOnboarding,
  type OnboardingPayload,
} from '@/api/profile';
import { OFFERED_PLANS, planById, type PlanId } from '@/utils/plans';
import { startCheckoutAndNavigate } from '@/utils/checkout';
import { useI18n } from '@/i18n/I18nProvider';
import {
  fetchOnboardingDraft,
  saveOnboardingDraft,
  type OnboardingChatFields,
  type OnboardingChatMessage,
} from '@/api/candidates';
import {
  PreferenceChat,
  draftToChatFields,
  fieldsToDraft,
  summaryChips,
} from '@/components/preference-chat';
import { filterPlacementMessages } from '@/utils/chatDisplay';
import { evaluateProfileReadiness, mergeCVIntoFields } from '@/utils/profileReadiness';
import { isChatReady } from '@/onboarding/chatHeuristic';
import { safeReplace } from '@/utils/safeNavigate';
import { useUserContext } from '@/hooks/useUserContext';
import { freeTierDashboardEnabled, pathMatchesStageHome } from '@/utils/userStage';
import {
  BasicsForm,
  answersToFields,
  withProfileDefaults,
  type BasicsAnswers,
} from '@/components/onboarding/BasicsForm';
import { refreshMyMatches } from '@/api/candidates';
import { isContentReturnPath, sanitizeReturnTo } from '@/auth/postLoginRedirect';
import { FIRST_MATCHES_PATH, markOnboardingCompleted } from '@/utils/onboardingGate';
import { Button } from '@/components/ui/Button';
import { Spinner } from '@/components/ui/Spinner';
import { FREE_TIER } from '@design/brand';
import { WhatsAppInvite } from '@/components/whatsapp/WhatsAppJoin';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import { productPriceFrom, useBillingPlans } from '@/utils/localPrice';
import { UsdCardOption } from '@/components/billing/UsdCardOption';

type Phase = 'profile' | 'chat' | 'plan';

function errorText(e: unknown, fallback: string): string {
  return e instanceof Error && e.message ? e.message : fallback;
}

// Only Starter is offered (owner decision 2026-11-29), so any ?plan= link, including an old
// ?plan=managed or ?plan=pro, lands on Starter.
function readPlanFromQuery(): PlanId {
  return 'starter';
}

/** ?plan= on the URL: the seeker came from a pricing "Choose plan" button. */
function wantsPlanFromQuery(): boolean {
  if (typeof window === 'undefined') return false;
  return new URLSearchParams(window.location.search).has('plan');
}

/** Where to go when onboarding is done: a job they were applying for, else first matches. */
function doneDestination(): string {
  if (typeof window === 'undefined') return FIRST_MATCHES_PATH;
  const next = new URLSearchParams(window.location.search).get('next');
  const dest = sanitizeReturnTo(next);
  return next && isContentReturnPath(dest) ? dest : FIRST_MATCHES_PATH;
}

/**
 * Funnel: sign-in → the onboarding minimum (three short screens: the work
 * you want, where, when you can start; CV optional) → first matches on the
 * dashboard → the subscription prompt there. The paywall step here is only
 * for seekers who came to buy (?plan=) or when the free tier is off; tapping
 * a plan only selects it and checkout starts from "Continue to payment".
 */
export default function Onboarding() {
  const { t } = useI18n();
  const { state, hasSession, ready, login } = useAuth();
  const wasAuthenticated = useRef(hasSession);
  const userCtx = useUserContext({ loadProfile: true });
  const freeTier = freeTierDashboardEnabled();

  // Canonical stage owns the island: entitled users never stay on paywall.
  useEffect(() => {
    if (!hasSession || userCtx.resolving || userCtx.stage === 'loading') return;
    if (userCtx.onboardingAllowed) return;
    if (pathMatchesStageHome(window.location.pathname, userCtx.homePath)) return;
    safeReplace(userCtx.homePath);
  }, [hasSession, userCtx.resolving, userCtx.stage, userCtx.onboardingAllowed, userCtx.homePath]);

  useEffect(() => {
    if (hasSession) {
      wasAuthenticated.current = true;
      return;
    }
    if (!ready || state !== 'unauthenticated') return;
    if (wasAuthenticated.current) {
      window.location.replace('/');
    }
  }, [hasSession, ready, state]);

  const [loginBusy, setLoginBusy] = useState(false);
  const [loginError, setLoginError] = useState<string | null>(null);

  async function onSignIn() {
    if (loginBusy) return;
    setLoginError(null);
    setLoginBusy(true);
    try {
      await login();
    } catch {
      setLoginError('Could not start sign-in. Try again in a moment.');
      setLoginBusy(false);
    }
  }

  // Stage drives default phase: paywall vs intake (single source of truth).
  const [phase, setPhase] = useState<Phase>('profile');
  const [fields, setFields] = useState<OnboardingChatFields>({});
  const [messages, setMessages] = useState<OnboardingChatMessage[]>([]);
  const [plan, setPlan] = useState<PlanId>(readPlanFromQuery);
  const billingPlans = useBillingPlans();
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [draftLoaded, setDraftLoaded] = useState(false);
  const [cvOnFile, setCvOnFile] = useState(false);
  const wizardStepRef = useRef<1 | 2 | 3>(1);
  const [chatSession, setChatSession] = useState(0);
  /** Prevent double auto-advance chat → plan. */
  const advancedToPlanRef = useRef(false);
  /** User explicitly chose "Edit in chat" from the paywall — do not snap back. */
  const userForcedChatRef = useRef(false);

  // Paywall users who came to buy (?plan=) or with the free tier off land on
  // the plans unless they asked to edit their answers. Everyone else answers
  // the onboarding questions (prefilled) and goes on to their matches.
  const planFirst = wantsPlanFromQuery() || !freeTier;
  const [finishing, setFinishing] = useState(false);
  const [finishError, setFinishError] = useState<string | null>(null);
  const profileSavedRef = useRef(false);
  useEffect(() => {
    if (userCtx.resolving || userCtx.stage === 'loading' || !draftLoaded) return;
    if (userCtx.stage !== 'onboarding_paywall' || !planFirst) return;
    if (userForcedChatRef.current) return;
    if (phase === 'plan') return;
    advancedToPlanRef.current = true;
    setPhase('plan');
  }, [userCtx.stage, userCtx.resolving, phase, draftLoaded, planFirst]);

  function bumpWizardStep(min: 1 | 2 | 3): 1 | 2 | 3 {
    const next = (wizardStepRef.current > min ? wizardStepRef.current : min) as 1 | 2 | 3;
    wizardStepRef.current = next;
    return next;
  }

  // Resume draft: skip chat when profile already complete or wizard past chat.
  useEffect(() => {
    if (!hasSession || draftLoaded) return;
    let cancelled = false;
    (async () => {
      let draft: Awaited<ReturnType<typeof fetchOnboardingDraft>>;
      let cv: Awaited<ReturnType<typeof fetchMeCV>>;
      let saved: Awaited<ReturnType<typeof fetchProfileFields>> = null;
      try {
        [draft, cv, saved] = await Promise.all([
          fetchOnboardingDraft(),
          fetchMeCV(),
          // The saved profile only fills gaps in the form: never fatal.
          fetchProfileFields().catch(() => null),
        ]);
      } catch (e) {
        if (cancelled) return;
        // Start fresh rather than spin forever, but say why the answers are gone.
        setLoadError(
          `We couldn't load your saved answers (${errorText(e, 'network error')}). You can start again below.`
        );
        setDraftLoaded(true);
        return;
      }
      if (cancelled) return;

      let f = withProfileDefaults(draftToChatFields(draft.fields), saved);
      let msgs = filterPlacementMessages(draft.messages ?? []);
      f = mergeCVIntoFields(f, cv);

      if (cv?.present) {
        setCvOnFile(true);
      }

      const readiness = evaluateProfileReadiness(cv, draft.fields);
      const step = (draft.step === 2 || draft.step === 3 ? draft.step : 1) as 1 | 2 | 3;
      wizardStepRef.current = step;

      // Straight to the plans only for a seeker who came to buy and has
      // already given the onboarding minimum (a job and a country).
      const hasMinimum = Boolean(
        f.target_job_title?.trim() && (f.preferred_countries?.length || f.country)
      );
      const skipChat =
        planFirst &&
        hasMinimum &&
        (step >= 2 || readiness.ready || (Boolean(cv?.placement_ready) && isChatReady(f)));

      if (skipChat) {
        if (msgs.length === 0) {
          msgs = [
            {
              role: 'assistant',
              content: 'Your profile is ready. Choose a plan below to start matching.',
            },
          ];
        }
        advancedToPlanRef.current = true;
        setPhase('plan');
        bumpWizardStep(2);
      }

      setFields(f);
      setMessages(msgs);
      // Restore only a plan that is still offered; an old draft with Managed lands on Starter.
      const draftPlan = draft.fields.plan;
      if (OFFERED_PLANS.some((p) => p.id === draftPlan)) {
        setPlan(draftPlan as PlanId);
      }
      setDraftLoaded(true);
    })();
    return () => {
      cancelled = true;
    };
  }, [hasSession, draftLoaded]);

  /**
   * The onboarding submit: save the answers (server source of truth for
   * "onboarding complete"), build the first matches (POST /me/matches/refresh
   * makes the match vector from the job title alone), then show them. A
   * failed save stops here with the reason; a failed match pass does not.
   */
  async function finish(f: OnboardingChatFields, extra: Partial<OnboardingPayload> = {}) {
    if (finishing) return;
    setFinishing(true);
    setFinishError(null);
    setFields(f);
    try {
      await saveOnboardingDraft(bumpWizardStep(2), fieldsToDraft(f, plan), messages);
    } catch (e) {
      console.warn('[onboarding] draft autosave failed', e);
    }
    try {
      await submitOnboarding({ ...profilePayload(plan, f), ...extra });
    } catch (e) {
      setFinishError(
        `We couldn't save your answers (${errorText(e, 'network error')}). Check your connection and try again.`
      );
      setFinishing(false);
      return;
    }
    profileSavedRef.current = true;
    markOnboardingCompleted();
    try {
      await refreshMyMatches();
    } catch (e) {
      // The dashboard runs it again; the answers are saved.
      console.warn('[onboarding] first match pass failed', e);
    }
    // Came to buy (?plan=) or the free tier is off: the plans next.
    if (!userCtx.entitled && planFirst) {
      advancedToPlanRef.current = true;
      setPhase('plan');
      setFinishing(false);
      return;
    }
    window.location.assign(doneDestination());
  }

  function finishBasics(a: BasicsAnswers) {
    const f = answersToFields(a, fields);
    const phone = a.phone.trim();
    void finish(f, {
      town: a.town.trim() || undefined,
      phone: phone || undefined,
      whatsapp_alerts: a.whatsapp || undefined,
    });
  }

  function openChat() {
    userForcedChatRef.current = true;
    advancedToPlanRef.current = false;
    setChatSession((n) => n + 1);
    setPhase('chat');
  }

  const chips = useMemo(() => summaryChips(fields), [fields]);

  function profilePayload(
    selected: PlanId,
    from: OnboardingChatFields = fields
  ): OnboardingPayload {
    const f = from;
    const opportunityCountries = f.preferred_countries?.length
      ? f.preferred_countries
      : f.country
        ? [f.country]
        : [];
    return {
      target_job_title: f.target_job_title?.trim() || '',
      experience_level: f.experience_level?.trim() || '',
      job_search_status: f.job_search_status ?? 'actively_looking',
      salary_min: f.salary_min ?? undefined,
      salary_max: f.salary_max ?? f.salary_min ?? undefined,
      currency: f.currency ?? 'USD',
      wants_ats_report: true,
      preferred_regions: f.preferred_regions ?? [],
      preferred_timezones: f.preferred_timezones ?? [],
      preferred_languages: f.preferred_languages ?? [],
      job_types: f.job_types ?? [],
      country: opportunityCountries[0] ?? f.country ?? '',
      town: f.town,
      plan: selected,
      agree_terms: true as const,
    };
  }

  /** Selecting a plan only selects it; payment starts from the confirm button. */
  function selectPlan(selected: PlanId) {
    if (submitting) return;
    setPlan(selected);
    setSubmitError(null);
  }

  /**
   * Saves the onboarding draft and the matching profile. The draft is an
   * autosave (the profile submit carries the same answers), so its failure
   * is logged, not fatal; a failed profile submit stops the flow and is shown.
   */
  async function persistProfile(step: 1 | 2 | 3, selected: PlanId) {
    // Answers already saved (this visit, or the server says onboarding is
    // complete): never overwrite the profile from a stale draft.
    if (profileSavedRef.current || userCtx.onboardingComplete === true) return;
    try {
      await saveOnboardingDraft(step, fieldsToDraft(fields, selected), messages);
    } catch (e) {
      console.warn('[onboarding] draft autosave failed', e);
    }
    try {
      await submitOnboarding(profilePayload(selected));
    } catch (e) {
      throw new Error(`We couldn't save your profile (${errorText(e, 'network error')}).`);
    }
  }

  /**
   * Explicit confirm: save the profile, then open hosted checkout for the
   * selected plan (currency "USD": by card in USD where offered).
   */
  async function confirmPayment(currency?: string) {
    if (submitting) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      await persistProfile(bumpWizardStep(3), plan);
      try {
        await startCheckoutAndNavigate({ plan_id: plan, currency });
      } catch (e) {
        throw new Error(
          `We couldn't start checkout (${errorText(e, 'network error')}). You have not been charged.`
        );
      }
    } catch (e) {
      setSubmitError(errorText(e, t('error.somethingWrong')));
      setSubmitting(false);
    }
  }

  /**
   * Exit without paying. With the free tier on, the dashboard (free shortlist)
   * is the destination; with the hard paywall, public job search.
   */
  async function skipForNow() {
    if (submitting) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      await persistProfile(bumpWizardStep(2), plan);
      window.location.assign(freeTier ? FIRST_MATCHES_PATH : '/search/');
    } catch (e) {
      setSubmitError(errorText(e, t('error.somethingWrong')));
      setSubmitting(false);
    }
  }

  /** Keep answers but exit onboarding — no subscription, back to browsing jobs
   *  (not "/", which sends signed-in users to their stage home). */
  async function saveAndExit() {
    if (submitting) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      await persistProfile(bumpWizardStep(2), plan);
      window.location.assign('/jobs/');
    } catch (e) {
      setSubmitError(errorText(e, t('error.somethingWrong')));
      setSubmitting(false);
    }
  }

  if (!ready) {
    return (
      <div className="container-narrow flex min-h-[40vh] items-center justify-center" role="status">
        <Spinner size={28} />
        <span className="sr-only">Loading</span>
      </div>
    );
  }

  if (!hasSession) {
    return (
      <div className="container-narrow py-16 sm:py-24">
        <div className="well mx-auto max-w-md text-center">
          <h1 className="text-3xl">Create your free profile</h1>
          <p className="mt-3 text-secondary">
            Sign in, tell us the job you want, and get a shortlist that fits. It takes about a
            minute.
          </p>
          <Button className="mt-6" size="lg" loading={loginBusy} onClick={() => void onSignIn()}>
            {loginBusy ? 'Signing in…' : 'Sign in to start'}
          </Button>
          {loginError && (
            <p className="field-error" role="alert">
              {loginError}
            </p>
          )}
          <p className="mt-5 text-sm">
            <a href="/jobs/" className="link">
              Browse jobs instead
            </a>
          </p>
        </div>
      </div>
    );
  }

  const loadErrorNote = loadError && (
    <p className="callout-danger" role="alert">
      {loadError}
    </p>
  );

  if (phase === 'profile') {
    return (
      <div className="container-narrow py-6 sm:py-14" data-user-stage={userCtx.stage}>
        <div className="mx-auto flex max-w-xl flex-col gap-5">
          {loadErrorNote}
          <header>
            <h1 className="text-3xl sm:text-4xl">
              <span className="tone-light">Let&apos;s find</span> your next job.
            </h1>
            <p className="mt-2 text-secondary">
              Three quick questions so we can start matching you.
            </p>
          </header>
          {draftLoaded ? (
            <BasicsForm
              initial={fields}
              cvOnFile={cvOnFile}
              busy={finishing}
              error={
                finishError && (
                  <p className="callout-danger" role="alert">
                    {finishError}
                  </p>
                )
              }
              onStep={(a) => {
                const f = answersToFields(a, fields);
                void saveOnboardingDraft(bumpWizardStep(1), fieldsToDraft(f, plan), messages).catch(
                  (e) => console.warn('[onboarding] draft autosave failed', e)
                );
              }}
              onFinish={finishBasics}
              onPreferChat={openChat}
            />
          ) : (
            <div className="flex items-center gap-3 text-secondary" role="status">
              <Spinner size={18} /> Loading your answers…
            </div>
          )}
        </div>
      </div>
    );
  }

  if (phase === 'chat') {
    return (
      <div
        className="flex min-h-[min(100dvh,40rem)] flex-col bg-surface-muted"
        data-user-stage={userCtx.stage}
      >
        <div className="mx-auto w-full max-w-2xl space-y-3 px-gutter pt-6">
          {loadErrorNote}
          {finishError && (
            <p className="callout-danger" role="alert">
              {finishError}
            </p>
          )}
          <header className="flex flex-wrap items-end justify-between gap-2">
            <h1 className="text-2xl">Tell us what you want next</h1>
            <button type="button" className="link text-sm" onClick={() => setPhase('profile')}>
              Use the quick form instead
            </button>
          </header>
        </div>
        {draftLoaded ? (
          <PreferenceChat
            key={chatSession}
            mode="intake"
            initialFields={fields}
            initialMessages={messages}
            plan={plan}
            cvOnFile={cvOnFile}
            showCompleteAction
            completeLabel="Continue"
            className="flex min-h-0 flex-1 flex-col"
            onFieldsChange={(f, meta) => {
              setFields(f);
              setMessages(meta.messages);
              const step = bumpWizardStep(meta.ready ? 2 : 1);
              void saveOnboardingDraft(step, fieldsToDraft(f, plan), meta.messages).catch((e) =>
                console.warn('[onboarding] draft autosave failed', e)
              );
              // Parent-level advance: survives chat remounts and missed autoComplete.
              if (meta.ready) {
                void finish(f);
              }
            }}
            onComplete={(f, meta) => {
              setMessages(meta?.messages ?? messages);
              void finish(f);
            }}
          />
        ) : (
          <div
            className="flex flex-1 items-center justify-center gap-3 text-secondary"
            role="status"
          >
            <Spinner size={18} /> Loading your answers…
          </div>
        )}
      </div>
    );
  }

  // ── Step 2: choose free or a plan, then confirm ─────────────────────────
  const selectedPlan = planById(plan);
  const selectedPrice = productPriceFrom(billingPlans, plan);
  return (
    <div className="container-narrow py-8 sm:py-14" data-user-stage={userCtx.stage}>
      <div className="mx-auto flex max-w-xl flex-col gap-6">
        {loadErrorNote}
        <header>
          <h1 className="text-4xl">
            <span className="tone-light">Your profile</span> is ready.
          </h1>
          <p className="lead mt-3">
            {freeTier
              ? `Start free with your top ${FREE_TIER.visibleMatches} matches, or pick a plan to see every match.`
              : 'Pick a plan to start matching.'}
          </p>
        </header>

        {chips.length > 0 && (
          <div className="well flex flex-col gap-3 py-4">
            <ul className="flex flex-wrap gap-2" aria-label="Your answers">
              {chips.map((c) => (
                <li key={c.key} className="tag max-w-full bg-surface">
                  <span className="font-normal text-secondary">{c.label}</span>
                  <span className="truncate">{c.value}</span>
                </li>
              ))}
            </ul>
            <button
              type="button"
              onClick={() => {
                // Stay on the form: without this the paywall stage snaps back to plans.
                userForcedChatRef.current = true;
                setPhase('profile');
              }}
              className="link self-start text-sm"
            >
              Change answers
            </button>
          </div>
        )}

        <div className="flex flex-col gap-3" role="radiogroup" aria-label="Choose a plan">
          {OFFERED_PLANS.map((p) => {
            const selected = plan === p.id;
            return (
              <button
                key={p.id}
                type="button"
                role="radio"
                aria-checked={selected}
                data-plan={p.id}
                disabled={submitting}
                onClick={() => selectPlan(p.id)}
                className={`flex w-full items-start gap-4 rounded-xl border-[1.5px] p-4 text-left transition-colors disabled:cursor-not-allowed sm:p-5 ${
                  selected
                    ? 'border-brand bg-brand-soft'
                    : 'border-muted bg-surface hover:border-muted-strong'
                }`}
              >
                <span
                  aria-hidden="true"
                  className={`mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full border-2 ${
                    selected ? 'border-brand' : 'border-muted-strong'
                  }`}
                >
                  {selected && <span className="h-3 w-3 rounded-full bg-brand" />}
                </span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-baseline justify-between gap-2">
                    <span className="text-lg font-bold text-main">{p.name}</span>
                    <span className="shrink-0 text-right font-bold text-main">
                      {productPriceFrom(billingPlans, p.id).display}
                      <span className="block text-xs font-medium text-secondary">a month</span>
                    </span>
                  </span>
                  <span className="mt-1 block text-sm text-secondary">{p.tagline}</span>
                </span>
              </button>
            );
          })}
        </div>

        <div className="flex flex-col gap-3">
          <Button
            size="lg"
            block
            onClick={() => void confirmPayment(selectedPrice.currency || undefined)}
            disabled={submitting}
            loading={submitting}
            data-testid="confirm-payment"
          >
            {submitting
              ? 'Opening checkout…'
              : `Continue to payment: ${selectedPlan.name}, ${selectedPrice.display}`}
          </Button>
          <UsdCardOption
            usd={selectedPrice.usdCard}
            disabled={submitting}
            onClick={() => void confirmPayment('USD')}
            className="self-center"
          />
          {submitError && (
            <p className="callout-danger" role="alert">
              {submitError}
            </p>
          )}
          <p className="text-center text-sm text-secondary">
            Renews every month until you cancel. You are only charged after you confirm on the
            payment page. {paymentMethodsSentence(selectedPrice.methods)}{' '}
            <a href="/terms/" className="link">
              Terms
            </a>{' '}
            ·{' '}
            <a href="/privacy/" className="link">
              Privacy
            </a>
          </p>
        </div>

        <div className="flex flex-col items-center gap-2 border-t border-muted pt-6 text-center">
          <Button
            variant="secondary"
            block
            disabled={submitting}
            onClick={() => void skipForNow()}
            data-testid="start-free"
          >
            {freeTier ? 'Skip for now: start with the free shortlist' : 'Skip for now: browse jobs'}
          </Button>
          <button
            type="button"
            disabled={submitting}
            onClick={() => void saveAndExit()}
            className="link mt-1 text-sm"
          >
            Save my answers and exit
          </button>
        </div>

        {/* Optional next step, whatever they choose above. */}
        <div className="border-t border-muted pt-6">
          <WhatsAppInvite
            placement="onboarding"
            text="Optional: join our WhatsApp group for new-job updates and quick help."
          />
        </div>
      </div>
    </div>
  );
}
