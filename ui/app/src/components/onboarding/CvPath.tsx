import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import {
  fetchMeCV,
  fetchProfileFields,
  uploadCV,
  uploadErrorMessage,
  waitForCVStructure,
  type ProfileFieldsPayload,
} from '@/api/profile';
import { Button } from '@/components/ui/Button';
import { Spinner } from '@/components/ui/Spinner';
import { EXPERIENCE_LEVELS, REMOTE_ONLY } from '@/constants/countries';
import {
  AVAILABILITY,
  LANGUAGES,
  basicsCopy,
  defaultLanguages,
  homeLanguage,
  languageCodes,
  isEmploymentType,
} from '@/onboarding/basics';
import {
  cvAnswersToPayload,
  cvReviewFrom,
  cvReviewMissing,
  type CvReview,
} from '@/onboarding/cvPath';
import type { OnboardingPayload } from '@/api/profile';
import { baseTag } from '@/utils/locale';
import { useVisitorCountry } from '@/utils/visitorCountry';
import { CountryPicker } from './CountryPicker';
import { CvUploadZone, validateCvFile, type CvUploadState } from './CvUploadZone';

type Screen = 'upload' | 'reading' | 'review';

/** How long the reading screen waits for the CV reading before showing what it has. */
const READ_WAIT_MS = 60_000;

/**
 * The "I have a CV" onboarding: upload it, wait while it is read, then one
 * screen with everything found (job, experience, place, languages, skills,
 * education, contact details) to confirm or change. Only what the CV did
 * not give is asked, and only the job and the country (or Remote) are
 * required: the server's onboarding minimum.
 */
export function CvPath({
  cvOnFile,
  initial,
  busy = false,
  error,
  onFinish,
  onNoCv,
}: {
  /** A CV is already on file: open on the review screen. */
  cvOnFile: boolean;
  /** What we already hold (draft + saved profile), for a seeker coming back. */
  initial: ProfileFieldsPayload | null;
  busy?: boolean;
  error?: ReactNode;
  onFinish: (payload: OnboardingPayload, review: CvReview) => void;
  /** "I don't have a CV after all": the simple path. */
  onNoCv: () => void;
}) {
  const [screen, setScreen] = useState<Screen>(cvOnFile ? 'review' : 'upload');
  const [upload, setUpload] = useState<CvUploadState>({ kind: 'idle' });
  const [found, setFound] = useState<ProfileFieldsPayload | null>(initial);
  const [readNote, setReadNote] = useState<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const headingRef = useRef<HTMLHeadingElement | null>(null);

  useEffect(() => () => abortRef.current?.abort(), []);
  useEffect(() => {
    requestAnimationFrame(() => headingRef.current?.focus());
  }, [screen]);

  async function onFile(file: File) {
    const invalid = validateCvFile(file);
    if (invalid) {
      setUpload({ kind: 'error', message: invalid });
      return;
    }
    setUpload({ kind: 'uploading', name: file.name });
    // One controller per upload, made before it starts: leaving the screen
    // (or "I don't have a CV") stops everything that follows it.
    abortRef.current?.abort();
    const ctl = new AbortController();
    abortRef.current = ctl;
    let res: Awaited<ReturnType<typeof uploadCV>>;
    try {
      res = await uploadCV(file);
    } catch (e) {
      if (ctl.signal.aborted) return;
      setUpload({ kind: 'error', message: `${file.name}: ${uploadErrorMessage(e).text}` });
      return;
    }
    if (ctl.signal.aborted) return;
    setUpload({ kind: 'done', name: file.name });
    if (res.profile_fields) {
      setFound(res.profile_fields);
      setScreen('review');
      return;
    }
    setScreen('reading');
    let doc: Awaited<ReturnType<typeof waitForCVStructure>> = null;
    try {
      doc = res.structure_job_id
        ? await waitForCVStructure(res.structure_job_id, {
            timeoutMs: READ_WAIT_MS,
            signal: ctl.signal,
            fetchDoc: fetchMeCV,
          })
        : null;
    } catch {
      // A failed check is treated like a slow reading: show what we have.
      doc = null;
    }
    if (ctl.signal.aborted) return;
    let fields = doc?.profile_fields ?? null;
    if (!fields) {
      // The reading is slow or failed: show what the profile holds so far.
      fields = await fetchProfileFields().catch(() => null);
      setReadNote(
        doc?.structure_status === 'failed'
          ? 'We could not read everything in your CV. Check the answers below.'
          : 'We are still reading your CV. Check the answers below; we add the rest when we finish.'
      );
    }
    if (ctl.signal.aborted) return;
    setFound(fields);
    setScreen('review');
  }

  function noCv() {
    abortRef.current?.abort();
    onNoCv();
  }

  if (screen === 'upload') {
    return (
      <section
        className="flex flex-col gap-5"
        aria-labelledby="cv-upload-title"
        data-testid="cv-path"
      >
        <div>
          <h2
            id="cv-upload-title"
            ref={headingRef}
            tabIndex={-1}
            className="text-2xl font-bold text-main outline-none sm:text-3xl"
          >
            Upload your CV
          </h2>
          <p className="mt-1 text-secondary">
            We read it and fill in your answers for you. You only check them.
          </p>
        </div>
        <CvUploadZone state={upload} onFile={(f) => void onFile(f)} />
        <button
          type="button"
          className="link min-h-[2.75rem] self-start font-semibold"
          onClick={noCv}
          data-testid="cv-none"
        >
          I don&apos;t have a CV. Answer a few questions instead.
        </button>
      </section>
    );
  }

  if (screen === 'reading') {
    return (
      <section
        className="flex flex-col items-center gap-4 py-10 text-center"
        aria-labelledby="cv-reading-title"
        data-testid="cv-reading"
      >
        <Spinner size={36} />
        <h2
          id="cv-reading-title"
          ref={headingRef}
          tabIndex={-1}
          className="text-2xl font-bold text-main outline-none"
        >
          Reading your CV…
        </h2>
        <p className="max-w-sm text-secondary" role="status">
          This usually takes under a minute. We are finding your jobs, experience, skills and
          education.
        </p>
        <button
          type="button"
          className="link min-h-[2.75rem] text-sm"
          onClick={() => {
            abortRef.current?.abort();
            void fetchProfileFields()
              .catch(() => null)
              .then((f) => {
                setFound(f);
                setReadNote(
                  'We are still reading your CV. Check the answers below; we add the rest when we finish.'
                );
                setScreen('review');
              });
          }}
        >
          Don&apos;t wait, show me now
        </button>
      </section>
    );
  }

  return (
    <CvReviewForm
      found={found}
      note={readNote}
      busy={busy}
      error={error}
      headingRef={headingRef}
      onReplace={() => {
        setUpload({ kind: 'idle' });
        setScreen('upload');
      }}
      onFinish={onFinish}
    />
  );
}

function CvReviewForm({
  found,
  note,
  busy,
  error,
  headingRef,
  onReplace,
  onFinish,
}: {
  found: ProfileFieldsPayload | null;
  note: string | null;
  busy: boolean;
  error?: ReactNode;
  headingRef: React.RefObject<HTMLHeadingElement | null>;
  onReplace: () => void;
  onFinish: (payload: OnboardingPayload, review: CvReview) => void;
}) {
  const [r, setR] = useState<CvReview>(() => cvReviewFrom(found));
  const [errors, setErrors] = useState<{ job?: string; country?: string }>({});
  const [searching, setSearching] = useState(false);
  // The likely languages are one tap (English, the country's, the browser's);
  // the rest are in "Add a language".
  const visitor = useVisitorCountry();
  const likely = new Set([
    ...defaultLanguages(r.country),
    homeLanguage(visitor),
    ...languageCodes(navigator.languages.map(baseTag)),
    ...r.languages,
  ]);
  const shownLanguages = LANGUAGES.filter((l) => likely.has(l.code));
  const [langsTouched, setLangsTouched] = useState(Boolean(found?.languages?.length));
  const ids = {
    job: useId(),
    exp: useId(),
    country: useId(),
    town: useId(),
    when: useId(),
  };
  const missing = cvReviewMissing(cvReviewFrom(found));
  const set = (patch: Partial<CvReview>) => setR((prev) => ({ ...prev, ...patch }));

  function submit(e: FormEvent) {
    e.preventDefault();
    if (busy || searching) return;
    const next: typeof errors = {};
    const job = r.job.trim();
    if (!job) next.job = 'Tell us the job you want.';
    else if (isEmploymentType(job)) next.job = basicsCopy('job.notType');
    if (!r.country) next.country = 'Choose the country you want to work in, or Remote.';
    setErrors(next);
    if (next.job) {
      document.getElementById(ids.job)?.focus();
      return;
    }
    if (next.country) {
      document.getElementById(ids.country)?.focus();
      return;
    }
    onFinish(cvAnswersToPayload(r), r);
  }

  const askedFirst = (key: 'job' | 'country') =>
    missing.includes(key) ? (
      <span className="ml-2 rounded-full bg-warning-soft px-2 py-0.5 text-xs font-semibold text-warning-ink">
        Not in your CV
      </span>
    ) : (
      <span className="ml-2 text-xs font-semibold text-brand-ink">From your CV</span>
    );

  return (
    <form
      noValidate
      onSubmit={submit}
      className="flex flex-col gap-5"
      aria-label="Check what we found in your CV"
      data-testid="cv-review"
    >
      <div>
        <h2
          ref={headingRef}
          tabIndex={-1}
          className="text-2xl font-bold text-main outline-none sm:text-3xl"
        >
          {missing.length
            ? 'Check your answers and add what is missing'
            : 'Here is what we found. Is it right?'}
        </h2>
        <p className="mt-1 text-secondary">Change anything that is wrong, then continue.</p>
      </div>
      {note && (
        <p className="callout" role="status">
          {note}
        </p>
      )}

      <div>
        <label htmlFor={ids.job} className="field-label">
          The job you want {askedFirst('job')}
        </label>
        <input
          id={ids.job}
          className="input-field"
          value={r.job}
          onChange={(e) => {
            setErrors((x) => ({ ...x, job: undefined }));
            set({ job: e.target.value });
          }}
          placeholder="For example: Accountant, Nurse, Driver"
          autoComplete="organization-title"
          maxLength={80}
          aria-invalid={errors.job ? true : undefined}
          aria-describedby={errors.job ? `${ids.job}-err` : undefined}
        />
        {errors.job && (
          <p id={`${ids.job}-err`} className="field-error" role="alert">
            {errors.job}
          </p>
        )}
        {r.roles.length > 0 && (
          <div className="mt-2">
            <p className="text-sm text-secondary">
              We also match you to these jobs from your CV. Change them later in CV and preferences.
            </p>
            <ul className="mt-1 flex flex-wrap gap-2" aria-label="Other jobs from your CV">
              {r.roles.map((role) => (
                <li key={role} className="tag bg-surface">
                  {role}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>

      <div>
        <label htmlFor={ids.exp} className="field-label">
          Your experience{' '}
          <span className="font-normal text-secondary">
            {r.years ? `(about ${r.years} years in your CV)` : '(optional)'}
          </span>
        </label>
        <select
          id={ids.exp}
          className="input-field"
          value={r.experience}
          onChange={(e) => set({ experience: e.target.value })}
        >
          <option value="">Not sure</option>
          {EXPERIENCE_LEVELS.map((x) => (
            <option key={x.value} value={x.value}>
              {x.label}
            </option>
          ))}
        </select>
      </div>

      <div>
        <label htmlFor={ids.country} className="field-label">
          Country you want to work in {askedFirst('country')}
        </label>
        <CountryPicker
          id={ids.country}
          value={r.country}
          onChange={(country) => {
            setErrors((x) => ({ ...x, country: undefined }));
            set(
              langsTouched || country === REMOTE_ONLY
                ? { country }
                : { country, languages: defaultLanguages(country) }
            );
          }}
          chooseLabel="Choose a country"
          onSearchingChange={setSearching}
          invalid={Boolean(errors.country)}
          describedBy={errors.country ? `${ids.country}-err` : undefined}
        />
        {errors.country && (
          <p id={`${ids.country}-err`} className="field-error" role="alert">
            {errors.country}
          </p>
        )}
      </div>

      <div>
        <label htmlFor={ids.town} className="field-label">
          Town or area <span className="font-normal text-secondary">(optional)</span>
        </label>
        <input
          id={ids.town}
          className="input-field"
          value={r.town}
          onChange={(e) => set({ town: e.target.value })}
          placeholder="Your town or neighbourhood"
          autoComplete="address-level2"
          maxLength={80}
        />
      </div>

      <fieldset>
        <legend className="field-label">Languages you can work in</legend>
        <div className="flex flex-wrap gap-2">
          {shownLanguages.map((l) => {
            const on = r.languages.includes(l.code);
            return (
              <button
                key={l.code}
                type="button"
                aria-pressed={on}
                onClick={() => {
                  setLangsTouched(true);
                  const next = on
                    ? r.languages.filter((x) => x !== l.code)
                    : [...r.languages, l.code];
                  set({ languages: next.length ? next : ['en'] });
                }}
                className={`min-h-[2.75rem] rounded-full border-[1.5px] px-4 font-semibold ${
                  on ? 'border-brand bg-brand-soft text-main' : 'border-muted text-secondary'
                }`}
              >
                {on ? '✓ ' : ''}
                {l.label}
              </button>
            );
          })}
          <select
            className="min-h-[2.75rem] rounded-full border-[1.5px] border-muted bg-surface px-4 font-semibold text-secondary"
            aria-label="Add a language"
            value=""
            onChange={(e) => {
              if (!e.target.value) return;
              setLangsTouched(true);
              set({ languages: [...r.languages, e.target.value] });
            }}
          >
            <option value="">Add a language</option>
            {LANGUAGES.filter((l) => !shownLanguages.includes(l)).map((l) => (
              <option key={l.code} value={l.code}>
                {l.label}
              </option>
            ))}
          </select>
        </div>
      </fieldset>

      <div>
        <label htmlFor={ids.when} className="field-label">
          When can you start?
        </label>
        <select
          id={ids.when}
          className="input-field"
          value={r.availability}
          onChange={(e) => set({ availability: e.target.value as CvReview['availability'] })}
        >
          {AVAILABILITY.map((v) => (
            <option key={v} value={v}>
              {basicsCopy(`when.${v}`)}
            </option>
          ))}
        </select>
      </div>

      {(r.skills.length > 0 || r.education || r.contacts > 0) && (
        <div className="well flex flex-col gap-3 py-4" data-testid="cv-found">
          <p className="font-semibold text-main">Also in your CV</p>
          {r.skills.length > 0 && (
            <div>
              <p className="text-sm text-secondary">Skills</p>
              <ul className="mt-1 flex flex-wrap gap-2" aria-label="Skills from your CV">
                {r.skills.map((s) => (
                  <li key={s} className="tag bg-surface">
                    {s}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {r.education && (
            <div>
              <p className="text-sm text-secondary">Education</p>
              <p className="text-main">{r.education}</p>
            </div>
          )}
          {r.contacts > 0 && (
            <p className="text-sm text-secondary">
              {r.contacts === 1
                ? 'We saved 1 contact detail from your CV.'
                : `We saved ${r.contacts} contact details from your CV.`}
            </p>
          )}
          <p className="text-sm text-secondary">
            You can change all of this later in CV and preferences.
          </p>
        </div>
      )}

      {error}

      <div className="sticky bottom-0 -mx-gutter flex flex-col gap-2 border-t border-muted bg-surface px-gutter py-3 sm:static sm:mx-0 sm:border-0 sm:bg-transparent sm:px-0 sm:py-0">
        <Button
          type="submit"
          size="lg"
          block
          loading={busy}
          disabled={busy || searching}
          data-testid="cv-confirm"
        >
          {busy ? 'Saving…' : 'Looks right, continue'}
        </Button>
        <button
          type="button"
          className="link min-h-[2.75rem] self-center text-sm"
          onClick={onReplace}
          disabled={busy}
        >
          Upload a different CV
        </button>
      </div>
    </form>
  );
}
