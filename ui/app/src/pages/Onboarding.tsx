import { useEffect, useMemo, useRef, useState } from 'react';
import { useAuth } from '@/providers/AuthProvider';
import {
  fetchMeCV,
  fetchProfileFields,
  submitOnboarding,
  type OnboardingPayload,
} from '@/api/profile';
import { OFFERED_PLANS, type PlanId } from '@/utils/plans';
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
import { withProfileDefaults } from '@/onboarding/profileDefaults';
import { BigChoice } from '@/components/onboarding/BigChoice';
import { CvPath } from '@/components/onboarding/CvPath';
import { SimplePath } from '@/components/onboarding/SimplePath';
import { PlanComparison } from '@/components/onboarding/PlanComparison';
import {
  simpleAnswersFromFields,
  simpleAnswersToFields,
  simpleAnswersToPayload,
  type SimpleAnswers,
} from '@/onboarding/simplePath';
import type { ProfileFieldsPayload } from '@/api/profile';
import { refreshMyMatches } from '@/api/candidates';
import { isContentReturnPath, sanitizeReturnTo } from '@/auth/postLoginRedirect';
import { FIRST_MATCHES_PATH, markOnboardingCompleted } from '@/utils/onboardingGate';
import { Button } from '@/components/ui/Button';
import { Spinner } from '@/components/ui/Spinner';
import { WhatsAppInvite } from '@/components/whatsapp/WhatsAppJoin';
import { productPriceFrom, useBillingPlans } from '@/utils/localPrice';

type Phase = 'profile' | 'chat' | 'plan';
/** Onboarding's first screen: "Do you have a CV?", then one of two paths. */
type Path = 'start' | 'cv' | 'simple';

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
 * Funnel: sign-in → "Do you have a CV?" → either the CV path (upload, then
 * confirm what was read and add only what is missing) or the simple path
 * (one plain question per screen, only what fits the work) → the onboarding
 * minimum (a job, and a country or Remote) is saved → a seeker without a
 * plan sees free and the paid plan side by side at the local price, with
 * "Continue free" always there → their dashboard (or the job they were
 * applying for).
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
  const [savedProfile, setSavedProfile] = useState<ProfileFieldsPayload | null>(null);
  const [path, setPath] = useState<Path>('start');
  const cvQuestionRef = useRef<HTMLHeadingElement | null>(null);
  const cameBackRef = useRef(false);
  // Back from a path to the CV question: focus it, so a screen reader hears it.
  useEffect(() => {
    if (path !== 'start') {
      cameBackRef.current = true;
      return;
    }
    if (cameBackRef.current) requestAnimationFrame(() => cvQuestionRef.current?.focus());
  }, [path]);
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
      setSavedProfile(saved ?? cv?.profile_fields ?? null);
      // Coming back: a CV on file reopens its review; answers already given
      // reopen the simple path with them; otherwise the first question.
      setPath(
        cv?.present
          ? 'cv'
          : f.target_job_title?.trim() || f.job_types?.length || f.preferred_countries?.length
            ? 'simple'
            : 'start'
      );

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
  async function finish(
    f: OnboardingChatFields,
    payload: OnboardingPayload = profilePayload(plan, f)
  ) {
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
      await submitOnboarding({ ...payload, plan });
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
    // Without a plan: free and the paid plan side by side next.
    if (!userCtx.entitled) {
      advancedToPlanRef.current = true;
      setPhase('plan');
      setFinishing(false);
      return;
    }
    window.location.assign(doneDestination());
  }

  function finishSimple(a: SimpleAnswers) {
    void finish(simpleAnswersToFields(a, fields), simpleAnswersToPayload(a));
  }

  function autosaveSimple(a: SimpleAnswers) {
    const f = simpleAnswersToFields(a, fields);
    void saveOnboardingDraft(bumpWizardStep(1), fieldsToDraft(f, plan), messages).catch((e) =>
      console.warn('[onboarding] draft autosave failed', e)
    );
  }

  function finishCv(payload: OnboardingPayload) {
    const f: OnboardingChatFields = {
      ...fields,
      target_job_title: payload.target_job_title,
      job_types: payload.job_types,
      experience_level: payload.experience_level || fields.experience_level,
      country: payload.country,
      preferred_countries: payload.country ? [payload.country] : [],
      preferred_regions: payload.preferred_regions,
      preferred_languages: payload.preferred_languages,
      town: payload.town,
      job_search_status: payload.job_search_status,
    };
    void finish(f, payload);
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
      window.location.assign(freeTier ? doneDestination() : '/search/');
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
            Sign in and tell us the job you want, so we can email you very strong matches. It takes
            about a minute.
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
    const finishNote = finishError && (
      <p className="callout-danger" role="alert">
        {finishError}
      </p>
    );
    return (
      <div className="container-narrow py-6 sm:py-14" data-user-stage={userCtx.stage}>
        <div className="mx-auto flex max-w-xl flex-col gap-5" data-onboarding-path={path}>
          {loadErrorNote}
          {path === 'start' && (
            <header>
              <h1 className="text-3xl sm:text-4xl">
                <span className="tone-light">Let&apos;s find</span> your next job.
              </h1>
              <p className="mt-2 text-secondary">A few quick answers and we start looking.</p>
            </header>
          )}
          {!draftLoaded ? (
            <div className="flex items-center gap-3 text-secondary" role="status">
              <Spinner size={18} /> Loading your answers…
            </div>
          ) : path === 'start' ? (
            <section className="flex flex-col gap-4" aria-labelledby="cv-question">
              <h2
                id="cv-question"
                ref={cvQuestionRef}
                tabIndex={-1}
                className="text-2xl font-bold text-main outline-none sm:text-3xl"
              >
                Do you have a CV?
              </h2>
              <BigChoice
                label="Do you have a CV?"
                testId="cv-choice"
                value=""
                options={[
                  {
                    value: 'cv',
                    label: 'Yes, I have a CV',
                    sub: 'Upload it and we fill in your answers.',
                    icon: '📄',
                  },
                  {
                    value: 'simple',
                    label: 'No, I don’t have a CV',
                    sub: 'Answer a few quick questions instead.',
                    icon: '💬',
                  },
                ]}
                onPick={(v) => setPath(v)}
              />
              <button
                type="button"
                className="link min-h-[2.75rem] self-center text-sm"
                onClick={openChat}
              >
                Prefer to answer in a chat?
              </button>
            </section>
          ) : path === 'cv' ? (
            <CvPath
              cvOnFile={cvOnFile}
              initial={savedProfile}
              busy={finishing}
              error={finishNote}
              onFinish={(payload) => finishCv(payload)}
              onNoCv={() => setPath('simple')}
            />
          ) : (
            <SimplePath
              initial={simpleAnswersFromFields(fields)}
              busy={finishing}
              error={finishNote}
              onStep={autosaveSimple}
              onFinish={finishSimple}
              onBackToStart={() => setPath('start')}
            />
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

  // ── The end of onboarding: free or the paid plan, side by side ────────
  const selectedPrice = productPriceFrom(billingPlans, plan);
  return (
    <div className="container-narrow py-8 sm:py-14" data-user-stage={userCtx.stage}>
      <div className="mx-auto flex max-w-3xl flex-col gap-6">
        {loadErrorNote}
        <header>
          <h1 className="text-3xl sm:text-4xl">
            <span className="tone-light">Your profile</span> is ready.
          </h1>
          <p className="lead mt-3">
            {freeTier
              ? 'Look for jobs yourself for free, or subscribe and we find the jobs that fit you and tell you the moment they appear.'
              : 'Subscribe to start matching.'}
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
              className="link min-h-[2.75rem] self-start text-sm"
            >
              Change answers
            </button>
          </div>
        )}

        <PlanComparison
          plan={plan}
          price={selectedPrice}
          submitting={submitting}
          onSubscribe={(currency) => void confirmPayment(currency)}
          onContinueFree={() => void skipForNow()}
          continueFreeLabel={freeTier ? 'Continue free' : 'Continue free: browse jobs'}
          error={
            submitError && (
              <p className="callout-danger" role="alert">
                {submitError}
              </p>
            )
          }
        />

        <div className="flex flex-col items-center gap-2 text-center">
          <button
            type="button"
            disabled={submitting}
            onClick={() => void saveAndExit()}
            className="link min-h-[2.75rem] text-sm"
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
