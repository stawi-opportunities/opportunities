import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { trackApplyResult } from '@/analytics/posthog';
import { pingApply } from '@/api/views';
import { startLoginReturningTo } from '@/auth/startLogin';
import { OPEN_FLAG_EVENT } from '@/components/FlagModal';
import { useAuth } from '@/providers/AuthProvider';
import { useSubscription } from '@/hooks/useSubscription';
import { onboardingComplete, onboardingPathFor } from '@/utils/onboardingGate';
import { atsJobId, isPostListing, posterLine } from '@/utils/postListing';
import type { OpportunitySnapshot } from '@/types/snapshot';
import { AutoApplyAssist } from './AutoApplyAssist';
import { applyCopy as c } from './copy';
import { COVER_NOTE_MAX, applyToJob, newApplyKey, type ApplyOutcome } from './api';

// One job page can mount more than one panel (mobile/desktop slots); keep a
// small ref count so the flag survives until the last one unmounts.
let activeApplyPanels = 0;
function setApplicationFlow(active: boolean): void {
  if (typeof document === 'undefined') return;
  activeApplyPanels = Math.max(0, activeApplyPanels + (active ? 1 : -1));
  document.documentElement.toggleAttribute('data-application-flow', activeApplyPanels > 0);
}

/** Where sign-in and onboarding bring the seeker back to. */
export function applyReturnPath(slug: string): string {
  return `/jobs/${encodeURIComponent(slug)}/#apply`;
}

/** "3 Dec 2026" for an RFC3339 time ("" when it cannot be read). */
export function appliedOn(iso: string): string {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
  });
}

/** Where a seeker sees what they applied to. */
export const MY_APPLICATIONS_PATH = '/dashboard/#applications';

type Sent = { kind: 'idle' } | { kind: 'sending' } | ApplyOutcome;

/**
 * Apply on Stawi CV, for a Stawi CV Hire job or a free job post (#apply).
 *
 * Signed out: sign in, back to #apply. Signed in without the onboarding
 * minimum: the same onboarding the rest of the site sends them through,
 * back to #apply. Then the consent statement (required) and an optional
 * note, sent with ApplyToJob. The signed-out markup matches
 * functions/_lib/job-page.ts applyPanelHtml, so the server-rendered panel
 * does not move when the island takes over.
 */
export function ApplyPanel({ snap, expired }: { snap: OpportunitySnapshot; expired: boolean }) {
  const { hasSession, ready, login, state } = useAuth();
  const signedIn = hasSession && state !== 'unauthenticated';
  const post = isPostListing(snap);
  const back = applyReturnPath(snap.slug);
  const [sent, setSent] = useState<Sent>({ kind: 'idle' });

  useEffect(() => {
    setApplicationFlow(true);
    return () => setApplicationFlow(false);
  }, []);

  // Back from sign-in or onboarding (…/#apply): bring the panel into view.
  useEffect(() => {
    if (signedIn && window.location.hash === '#apply') {
      document.getElementById('apply')?.scrollIntoView({ block: 'center' });
    }
  }, [signedIn]);

  let body: ReactNode;
  if (sent.kind === 'applied') {
    body = <Applied created={sent.created} at={sent.application.createdAt} />;
  } else if (expired || sent.kind === 'closed') {
    body = (
      <p className="mt-3 text-main" data-testid="apply-closed">
        {c('err.closed')}
      </p>
    );
  } else if (!signedIn || sent.kind === 'signin') {
    body = (
      <SignIn
        back={back}
        login={login}
        live={ready || hasSession}
        expiredSession={sent.kind === 'signin'}
      />
    );
  } else {
    body = (
      <SignedIn
        snap={snap}
        live={state === 'authenticated' || state === 'refreshing'}
        sent={sent}
        onSending={() => setSent({ kind: 'sending' })}
        onResult={(r) => {
          if (r.kind === 'applied' && r.created) pingApply(snap.slug);
          setSent(r);
        }}
      />
    );
  }

  return (
    <section
      id="apply"
      aria-labelledby="apply-heading"
      className="mt-8 scroll-mt-28 rounded-leaf bg-surface-muted p-5 sm:p-6"
      data-testid="apply-panel"
    >
      <h2 id="apply-heading" className="text-xl font-bold text-main">
        {c('panel.title')}
      </h2>
      {post && <p className="mt-1 text-sm text-secondary">{posterLine(snap)}</p>}
      <div aria-live="polite">{body}</div>
      {signedIn && !expired && sent.kind === 'idle' && snap.id && <AutoApplyAssist snap={snap} />}
      {post && (
        <p className="mt-4 text-sm text-secondary">
          {c('safety.lead')}
          <a
            href="#report"
            className="link"
            onClick={(e) => {
              e.preventDefault();
              window.dispatchEvent(new Event(OPEN_FLAG_EVENT));
            }}
          >
            {c('safety.report')}
          </a>
          .
        </p>
      )}
    </section>
  );
}

function SignIn({
  back,
  login,
  live,
  expiredSession,
}: {
  back: string;
  login: () => Promise<void>;
  /** The auth runtime can start a sign-in (else the link's href does). */
  live: boolean;
  expiredSession: boolean;
}) {
  const [error, setError] = useState('');
  return (
    <>
      <p className="mt-3 text-main">{expiredSession ? c('err.signin') : c('signin.lead')}</p>
      <a
        href={`/login/?next=${encodeURIComponent(back)}`}
        className="btn-primary btn-block btn-lg mt-4 h-auto whitespace-normal py-3 text-center leading-snug"
        rel="nofollow"
        data-testid="apply-signin"
        onClick={(e) => {
          if (!live) return;
          e.preventDefault();
          setError('');
          void startLoginReturningTo(login, back).then((r) => {
            if (!r.ok && r.message) setError(c('signin.error'));
          });
        }}
      >
        {c('signin.button')}
      </a>
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
    </>
  );
}

function SignedIn({
  snap,
  live,
  sent,
  onSending,
  onResult,
}: {
  snap: OpportunitySnapshot;
  live: boolean;
  sent: Sent;
  onSending: () => void;
  onResult: (r: ApplyOutcome) => void;
}) {
  const subQ = useSubscription();
  // The site's onboarding gate (server verdict; unknown never gates).
  const done = onboardingComplete(subQ.data);
  if (!live || (subQ.data == null && subQ.isLoading)) {
    return (
      <p className="mt-3 text-secondary" aria-busy="true" data-testid="apply-checking">
        {c('checking')}
      </p>
    );
  }
  if (done === false) {
    return (
      <>
        <p className="mt-3 text-main">{c('onboard.lead')}</p>
        <a
          href={onboardingPathFor(applyReturnPath(snap.slug))}
          className="btn-primary btn-block btn-lg mt-4 h-auto whitespace-normal py-3 text-center leading-snug"
          data-testid="apply-onboard"
        >
          {c('onboard.button')}
        </a>
      </>
    );
  }
  return <ApplyForm snap={snap} sent={sent} onSending={onSending} onResult={onResult} />;
}

function ApplyForm({
  snap,
  sent,
  onSending,
  onResult,
}: {
  snap: OpportunitySnapshot;
  sent: Sent;
  onSending: () => void;
  onResult: (r: ApplyOutcome) => void;
}) {
  const id = useId();
  const [consent, setConsent] = useState(false);
  const [note, setNote] = useState('');
  const [consentError, setConsentError] = useState(false);
  // One key per attempt: a resend after a lost answer is the same application.
  const key = useRef(newApplyKey());
  const consentRef = useRef<HTMLInputElement | null>(null);
  const sending = sent.kind === 'sending';
  const noteLen = note.trim().length;
  const noteTooLong = noteLen > COVER_NOTE_MAX;

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (sending) return;
    if (!consent) {
      setConsentError(true);
      consentRef.current?.focus();
      return;
    }
    if (noteTooLong) return;
    onSending();
    const r = await applyToJob(atsJobId(snap), note, key.current);
    trackApplyResult(r.kind, atsJobId(snap));
    // A definite answer ends the attempt; a lost one is retried with the same key.
    if (r.kind !== 'unavailable' && r.kind !== 'error') key.current = newApplyKey();
    onResult(r);
  }

  const problem =
    sent.kind === 'limit'
      ? c('err.limit')
      : sent.kind === 'unavailable'
        ? c('err.unavailable')
        : sent.kind === 'error'
          ? c('err.generic')
          : '';

  return (
    <form
      noValidate
      onSubmit={(e) => void submit(e)}
      className="mt-3 flex flex-col gap-4"
      data-testid="apply-form"
    >
      <p className="text-main">{c('panel.lead')}</p>
      <div>
        <label
          htmlFor={`${id}-consent`}
          className="flex min-h-12 cursor-pointer items-start gap-3 py-1 text-main"
        >
          <input
            ref={consentRef}
            id={`${id}-consent`}
            type="checkbox"
            className="mt-0.5 h-6 w-6 shrink-0 accent-brand"
            checked={consent}
            required
            aria-required="true"
            aria-invalid={consentError ? true : undefined}
            aria-describedby={consentError ? `${id}-consent-err` : undefined}
            onChange={(e) => {
              setConsent(e.target.checked);
              if (e.target.checked) setConsentError(false);
            }}
            data-testid="apply-consent"
          />
          <span>{c('consent.label')}</span>
        </label>
        {consentError && (
          <p id={`${id}-consent-err`} className="field-error" role="alert">
            {c('consent.error')}
          </p>
        )}
      </div>
      <div>
        <label htmlFor={`${id}-note`} className="field-label">
          {c('note.label')} <span className="font-normal text-secondary">({c('optional')})</span>
        </label>
        <textarea
          id={`${id}-note`}
          className="input-field min-h-[6rem]"
          value={note}
          onChange={(e) => setNote(e.target.value)}
          maxLength={COVER_NOTE_MAX + 200}
          rows={3}
          aria-invalid={noteTooLong ? true : undefined}
          aria-describedby={`${id}-note-hint ${id}-note-count`}
          data-testid="apply-note"
        />
        <p id={`${id}-note-hint`} className="field-hint">
          {c('note.hint')}
        </p>
        <p
          id={`${id}-note-count`}
          className={`text-sm ${noteTooLong ? 'font-semibold text-danger-ink' : 'text-secondary'}`}
        >
          {noteTooLong
            ? c('note.long', { max: COVER_NOTE_MAX })
            : c('note.count', { n: noteLen, max: COVER_NOTE_MAX })}
        </p>
      </div>
      {problem && (
        <p
          className={sent.kind === 'limit' ? 'callout-warn' : 'callout-danger'}
          role="alert"
          data-testid="apply-error"
        >
          {problem}
        </p>
      )}
      <button
        type="submit"
        className="btn-primary btn-block btn-lg"
        disabled={sending || noteTooLong}
        aria-busy={sending || undefined}
        data-testid="apply-submit"
      >
        {sending ? c('submitting') : c('submit')}
      </button>
    </form>
  );
}

function Applied({ created, at }: { created: boolean; at: string }) {
  const ref = useRef<HTMLParagraphElement | null>(null);
  useEffect(() => ref.current?.focus(), []);
  const when = appliedOn(at);
  return (
    <div className="mt-3 flex flex-col gap-3" data-testid="apply-done" data-created={created}>
      <p ref={ref} tabIndex={-1} className="text-lg font-semibold text-main outline-none">
        {created || !when ? c('done.lead') : c('done.already', { date: when })}
      </p>
      {!created && when && <p className="text-secondary">{c('done.alreadyLead')}</p>}
      <a
        href={MY_APPLICATIONS_PATH}
        className="btn-secondary btn-block btn-lg"
        data-testid="apply-mine"
      >
        {c('done.mine')}
      </a>
    </div>
  );
}
