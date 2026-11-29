import { PlanPriceText } from '@/components/billing/PlanPriceText';
import { UsdCardLink } from '@/components/billing/UsdCardLink';
import { usePlanPrice } from '@/utils/localPrice';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import { fetchMeCV, submitOnboarding } from '@/api/profile';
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
import { UserStageBanner } from '@/components/UserStageBanner';
import { freeTierDashboardEnabled, pathMatchesStageHome } from '@/utils/userStage';

type Phase = 'chat' | 'plan';

function errorText(e: unknown, fallback: string): string {
  return e instanceof Error && e.message ? e.message : fallback;
}

// Only Starter is offered (owner decision 2026-11-29), so any ?plan= link, including an old
// ?plan=managed or ?plan=pro, lands on Starter.
function readPlanFromQuery(): PlanId {
  return 'starter';
}

/**
 * Funnel: sign-in → intake chat (auto-advances when ready) → compact paywall.
 * On the paywall, tapping a plan only selects it; checkout starts from the
 * explicit "Continue to payment" button. "Skip for now" goes to the dashboard
 * when the free tier is on (site-params freeTierDashboard), else to search.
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
  const [phase, setPhase] = useState<Phase>('chat');
  const [fields, setFields] = useState<OnboardingChatFields>({});
  const [messages, setMessages] = useState<OnboardingChatMessage[]>([]);
  const [plan, setPlan] = useState<PlanId>(readPlanFromQuery);
  const planPrice = usePlanPrice(plan);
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

  // Once stage is known, paywall users land on plan unless they asked to edit chat.
  useEffect(() => {
    if (userCtx.resolving || userCtx.stage === 'loading' || !draftLoaded) return;
    if (userCtx.stage !== 'onboarding_paywall') return;
    if (userForcedChatRef.current) return;
    if (phase === 'plan') return;
    advancedToPlanRef.current = true;
    setPhase('plan');
  }, [userCtx.stage, userCtx.resolving, phase, draftLoaded]);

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
      try {
        [draft, cv] = await Promise.all([fetchOnboardingDraft(), fetchMeCV()]);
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

      let f = draftToChatFields(draft.fields);
      let msgs = filterPlacementMessages(draft.messages ?? []);
      f = mergeCVIntoFields(f, cv);

      if (cv?.present) {
        setCvOnFile(true);
      }

      const readiness = evaluateProfileReadiness(cv, draft.fields);
      const step = (draft.step === 2 || draft.step === 3 ? draft.step : 1) as 1 | 2 | 3;
      wizardStepRef.current = step;

      const skipChat =
        step >= 2 || readiness.ready || (Boolean(cv?.placement_ready) && isChatReady(f));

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

  const goToPlan = useCallback(
    async (f: OnboardingChatFields, msgs: OnboardingChatMessage[]) => {
      setFields(f);
      setMessages(msgs);
      if (phase === 'plan') return;
      userForcedChatRef.current = false;
      advancedToPlanRef.current = true;
      setPhase('plan');
      const step = bumpWizardStep(2);
      try {
        await saveOnboardingDraft(step, fieldsToDraft(f, plan), msgs);
      } catch {
        /* non-blocking */
      }
    },
    [phase, plan]
  );

  function openChat() {
    userForcedChatRef.current = true;
    advancedToPlanRef.current = false;
    setChatSession((n) => n + 1);
    setPhase('chat');
  }

  const chips = useMemo(() => summaryChips(fields), [fields]);

  function profilePayload(selected: PlanId) {
    const opportunityCountries = fields.preferred_countries?.length
      ? fields.preferred_countries
      : fields.country
        ? [fields.country]
        : [];
    return {
      target_job_title: fields.target_job_title?.trim() || '',
      experience_level: fields.experience_level?.trim() || '',
      job_search_status: fields.job_search_status ?? 'actively_looking',
      salary_min: fields.salary_min ?? undefined,
      salary_max: fields.salary_max ?? fields.salary_min ?? undefined,
      currency: fields.currency ?? 'USD',
      wants_ats_report: true,
      preferred_regions: fields.preferred_regions ?? [],
      preferred_timezones: fields.preferred_timezones ?? [],
      preferred_languages: fields.preferred_languages ?? [],
      job_types: fields.job_types ?? [],
      country: opportunityCountries[0] ?? fields.country ?? '',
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

  /** Explicit confirm: save the profile, then open hosted checkout for the selected plan. */
  async function confirmPayment() {
    if (submitting) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      await persistProfile(bumpWizardStep(3), plan);
      try {
        await startCheckoutAndNavigate({ plan_id: plan });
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
      window.location.assign(freeTier ? '/dashboard/' : '/search/');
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
      <div className="flex min-h-[40vh] items-center justify-center text-sm text-secondary">
        Loading…
      </div>
    );
  }

  if (!hasSession) {
    return (
      <div className="mx-auto flex max-w-sm flex-col items-center px-4 py-20 text-center">
        <h1 className="text-xl font-semibold text-gray-900 dark:text-white">Sign in to continue</h1>
        <p className="mt-2 text-sm text-gray-600 dark:text-stone-300">
          Secure sign-in — then a short profile chat and subscribe to unlock matches.
        </p>
        <button
          type="button"
          onClick={() => void onSignIn()}
          disabled={loginBusy}
          className="mt-6 inline-flex items-center rounded-full bg-navy-900 px-6 py-3 text-sm font-semibold text-white hover:bg-navy-800 disabled:opacity-70"
        >
          {loginBusy ? 'Signing in…' : 'Sign in'}
        </button>
        {loginError && (
          <p className="mt-3 text-sm text-red-600" role="alert">
            {loginError}
          </p>
        )}
        <a href="/search/" className="mt-4 text-sm text-gray-500 hover:underline">
          Browse jobs instead
        </a>
      </div>
    );
  }

  if (phase === 'chat') {
    return (
      <div
        className="flex min-h-[min(100dvh,40rem)] flex-col bg-stone-50/80 dark:bg-navy-950"
        data-user-stage={userCtx.stage}
      >
        <div className="mx-auto w-full max-w-2xl space-y-3 px-4 pt-4">
          <UserStageBanner stage={userCtx} />
          {loadError && (
            <p className="rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700" role="alert">
              {loadError}
            </p>
          )}
          <header className="px-0.5">
            <p className="text-xs font-semibold uppercase tracking-wide text-sky-700 dark:text-sky-300">
              {userCtx.label}
            </p>
            <h1 className="mt-0.5 text-lg font-semibold tracking-tight text-gray-900 dark:text-white">
              Tell us what you want next
            </h1>
            <p className="mt-1 text-sm text-gray-600 dark:text-stone-300">{userCtx.summary}</p>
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
            completeLabel="Continue to subscribe"
            className="flex min-h-0 flex-1 flex-col"
            onFieldsChange={(f, meta) => {
              setFields(f);
              setMessages(meta.messages);
              const step = bumpWizardStep(meta.ready ? 2 : 1);
              void saveOnboardingDraft(step, fieldsToDraft(f, plan), meta.messages).catch(
                () => undefined
              );
              // Parent-level advance: survives chat remounts and missed autoComplete.
              if (meta.ready) {
                void goToPlan(f, meta.messages);
              }
            }}
            onComplete={(f, meta) => void goToPlan(f, meta?.messages ?? messages)}
          />
        ) : (
          <div className="flex flex-1 items-center justify-center text-sm text-secondary">
            Loading…
          </div>
        )}
      </div>
    );
  }

  // ── Compact paywall ───────────────────────────────────────────────────
  return (
    <div
      className="mx-auto flex w-full max-w-lg flex-col px-4 py-10 sm:px-6"
      data-user-stage={userCtx.stage}
    >
      <div className="mb-5">
        <UserStageBanner stage={userCtx} />
      </div>
      {loadError && (
        <p className="mb-5 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700" role="alert">
          {loadError}
        </p>
      )}
      <header className="mb-6 text-center">
        <p className="text-xs font-semibold uppercase tracking-wide text-emerald-700 dark:text-emerald-400">
          {userCtx.label}
        </p>
        <h1 className="mt-1 text-2xl font-bold tracking-tight text-gray-900 dark:text-white sm:text-3xl">
          Subscribe to unlock matches
        </h1>
        <p className="mt-2 text-sm text-gray-600 dark:text-stone-300">{userCtx.summary}</p>
      </header>

      {chips.length > 0 && (
        <div className="mb-5 rounded-2xl border border-stone-200 bg-stone-50 px-4 py-3 dark:border-navy-700 dark:bg-navy-900/60">
          <div className="flex flex-wrap gap-2">
            {chips.map((c) => (
              <span
                key={c.key}
                className="inline-flex max-w-full items-center rounded-full bg-white px-2.5 py-1 text-xs text-stone-700 ring-1 ring-stone-200 dark:bg-navy-800 dark:text-stone-200 dark:ring-navy-600"
              >
                <span className="mr-1 text-stone-400">{c.label}</span>
                <span className="truncate font-medium">{c.value}</span>
              </span>
            ))}
          </div>
          <button
            type="button"
            onClick={openChat}
            className="mt-2 text-xs font-medium text-navy-800 underline-offset-2 hover:underline dark:text-blue-300"
          >
            Edit in chat
          </button>
        </div>
      )}

      <div className="space-y-3" role="radiogroup" aria-label="Choose a plan">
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
              className={`group flex w-full items-center gap-4 rounded-2xl border p-4 text-left transition disabled:opacity-60 ${
                selected
                  ? 'border-navy-900 bg-navy-900 text-white shadow-md dark:border-blue-500 dark:bg-blue-600'
                  : 'border-stone-200 bg-white text-gray-900 hover:border-navy-400 hover:shadow-sm dark:border-navy-700 dark:bg-navy-900 dark:text-white dark:hover:border-navy-500'
              } ${p.highlight && !selected ? 'ring-2 ring-accent-400/40' : ''}`}
            >
              <div className="min-w-0 flex-1">
                <div className="flex items-baseline justify-between gap-2">
                  <span className="text-base font-semibold">{p.name}</span>
                  <span
                    className={`shrink-0 text-sm font-semibold ${selected ? 'text-white' : 'text-gray-700 dark:text-stone-200'}`}
                  >
                    <PlanPriceText plan={p.id} />
                    <span className="font-normal">/mo</span>
                  </span>
                </div>
                <p
                  className={`mt-0.5 text-sm ${selected ? 'text-white' : 'text-gray-600 dark:text-stone-300'}`}
                >
                  {p.tagline}
                </p>
              </div>
              <span
                aria-hidden="true"
                className={`flex h-5 w-5 shrink-0 items-center justify-center rounded-full border-2 ${
                  selected ? 'border-white bg-white' : 'border-stone-400 dark:border-stone-500'
                }`}
              >
                {selected && <span className="h-2.5 w-2.5 rounded-full bg-navy-900" />}
              </span>
            </button>
          );
        })}
      </div>

      <button
        type="button"
        onClick={() => void confirmPayment()}
        disabled={submitting}
        aria-busy={submitting}
        data-testid="confirm-payment"
        className="mt-5 inline-flex min-h-[48px] w-full items-center justify-center rounded-full bg-navy-900 px-6 py-3 text-sm font-semibold text-white hover:bg-navy-800 disabled:opacity-70 dark:bg-blue-600 dark:hover:bg-blue-500"
      >
        {submitting
          ? 'Opening checkout…'
          : `Continue to payment: ${planById(plan).name}, ${planPrice.label}/mo`}
      </button>
      <UsdCardLink plan={plan} disabled={submitting} />

      {submitError && (
        <p className="mt-4 rounded-lg bg-red-50 px-3 py-2 text-sm text-red-700" role="alert">
          {submitError}
        </p>
      )}

      <p className="mt-5 text-center text-xs leading-relaxed text-gray-500 dark:text-stone-400">
        By continuing you agree to the{' '}
        <a href="/terms/" className="underline" target="_blank" rel="noreferrer">
          terms
        </a>{' '}
        and{' '}
        <a href="/privacy/" className="underline" target="_blank" rel="noreferrer">
          privacy policy
        </a>
        . Selected: <strong>{planById(plan).name}</strong>. Tap the other plan to switch; you are
        only charged after you continue to payment.
      </p>

      <div className="mt-6 border-t border-stone-200 pt-4 dark:border-navy-700">
        <p className="text-center text-xs font-semibold uppercase tracking-wide text-gray-500 dark:text-stone-400">
          Not ready to subscribe?
        </p>
        <div className="mt-3 flex flex-col items-center justify-center gap-2 sm:flex-row sm:gap-6">
          <button
            type="button"
            disabled={submitting}
            onClick={() => void skipForNow()}
            className="text-sm font-medium text-gray-600 underline-offset-2 hover:text-gray-900 hover:underline disabled:opacity-50 dark:text-stone-300 dark:hover:text-white"
          >
            {freeTier
              ? 'Skip for now: use your free shortlist'
              : 'Skip for now: explore without matching'}
          </button>
          <button
            type="button"
            disabled={submitting}
            onClick={() => void saveAndExit()}
            className="text-sm font-medium text-gray-600 underline-offset-2 hover:text-gray-900 hover:underline disabled:opacity-50 dark:text-stone-300 dark:hover:text-white"
          >
            Save my answers &amp; exit
          </button>
        </div>
        <p className="mt-2 text-center text-xs text-gray-500 dark:text-stone-400">
          Your profile is saved either way — you can subscribe later from your account.
        </p>
      </div>
    </div>
  );
}
