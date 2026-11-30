import { useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import type { OnboardingChatFields } from '@/api/candidates';
import {
  uploadCV,
  uploadErrorMessage,
  waitForCVStructure,
  type ProfileFieldsPayload,
} from '@/api/profile';
import { Button } from '@/components/ui/Button';
import { ONBOARDING_COUNTRIES } from '@/constants/countries';
import {
  AVAILABILITY,
  LANGUAGES,
  MAX_OCCUPATIONS,
  OCCUPATIONS,
  basicsCopy as c,
  defaultLanguages,
  looksLikePhone,
  type Availability,
} from '@/onboarding/basics';
import { CvUploadZone, validateCvFile, type CvUploadState } from './CvUploadZone';
import { StepProgress } from './StepProgress';

/** What the three screens collect. Phone is never autosaved to the draft. */
export interface BasicsAnswers {
  occupations: string[];
  otherJob: string;
  country: string;
  town: string;
  languages: string[];
  availability: Availability;
  phone: string;
  whatsapp: boolean;
}

const KNOWN = new Set(OCCUPATIONS.map((o) => o.label.toLowerCase()));
const COUNTRY_CODES = new Set(ONBOARDING_COUNTRIES.map((x) => x.code));

/** Prefill from a saved draft (resume after abandoning mid-way). */
export function answersFromFields(f: OnboardingChatFields): BasicsAnswers {
  const picks = (f.job_types ?? []).filter((j) => KNOWN.has(j.toLowerCase()));
  const title = f.target_job_title?.trim() ?? '';
  const otherJob = title && !KNOWN.has(title.toLowerCase()) ? title : '';
  const rawCountry = (f.preferred_countries?.[0] ?? f.country ?? '').toUpperCase();
  const country = COUNTRY_CODES.has(rawCountry) ? rawCountry : '';
  const status = f.job_search_status as Availability | undefined;
  return {
    occupations: canonical(picks).slice(0, MAX_OCCUPATIONS),
    otherJob,
    country,
    town: f.town ?? '',
    languages: f.preferred_languages?.length ? f.preferred_languages : defaultLanguages(country),
    availability: status && AVAILABILITY.includes(status) ? status : 'actively_looking',
    phone: '',
    whatsapp: false,
  };
}

/** Draft / profile fields for these answers (the payload is built from them). */
export function answersToFields(
  a: BasicsAnswers,
  base: OnboardingChatFields
): OnboardingChatFields {
  const other = a.otherJob.trim();
  return {
    ...base,
    // The typed job wins; otherwise the first pick is the target title.
    target_job_title: other || a.occupations[0] || base.target_job_title,
    job_types: a.occupations,
    country: a.country,
    preferred_countries: [a.country],
    // Remote-only is not offered here; picking a country clears it.
    preferred_regions: (base.preferred_regions ?? []).filter((r) => r !== 'remote'),
    town: a.town.trim() || undefined,
    preferred_languages: a.languages,
    job_search_status: a.availability,
  };
}

function canonical(labels: string[]): string[] {
  return labels.map(
    (l) => OCCUPATIONS.find((o) => o.label.toLowerCase() === l.toLowerCase())?.label ?? l
  );
}

type Step = 1 | 2 | 3;

/**
 * Onboarding's minimum, on three short screens built for a cheap phone:
 * the work you want (one-tap occupations, or type it), where, and when you
 * can start (plus an optional phone number). A CV is an optional shortcut
 * that pre-fills the first two screens. Each step change autosaves.
 */
export function BasicsForm({
  initial,
  cvOnFile,
  busy = false,
  error,
  onStep,
  onFinish,
  onPreferChat,
}: {
  initial: OnboardingChatFields;
  cvOnFile: boolean;
  busy?: boolean;
  error?: ReactNode;
  /** Autosave hook: the answers so far, after each step. */
  onStep?: (answers: BasicsAnswers, step: Step) => void;
  onFinish: (answers: BasicsAnswers) => void;
  onPreferChat?: () => void;
}) {
  const [step, setStep] = useState<Step>(1);
  const [a, setA] = useState<BasicsAnswers>(() => answersFromFields(initial));
  const [langsTouched, setLangsTouched] = useState(Boolean(initial.preferred_languages?.length));
  const [errors, setErrors] = useState<{ job?: string; country?: string; phone?: string }>({});
  const [cv, setCv] = useState<CvUploadState>(
    cvOnFile ? { kind: 'done', name: 'Your CV' } : { kind: 'idle' }
  );
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const ids = { other: useId(), country: useId(), town: useId(), phone: useId(), wa: useId() };

  const set = (patch: Partial<BasicsAnswers>) => setA((prev) => ({ ...prev, ...patch }));

  function go(next: Step) {
    onStep?.(a, step);
    setStep(next);
    // Move focus to the new question so screen readers announce it.
    requestAnimationFrame(() => headingRef.current?.focus());
  }

  function togglePick(label: string) {
    const on = a.occupations.includes(label);
    if (!on && a.occupations.length >= MAX_OCCUPATIONS) {
      setErrors({ job: c('job.max') });
      return;
    }
    setErrors({});
    set({ occupations: on ? a.occupations.filter((x) => x !== label) : [...a.occupations, label] });
  }

  function setCountry(code: string) {
    setErrors((e) => ({ ...e, country: undefined }));
    set(langsTouched ? { country: code } : { country: code, languages: defaultLanguages(code) });
  }

  /** Fill empty answers from what the CV reading found. */
  function prefillFrom(pf: ProfileFieldsPayload | undefined) {
    if (!pf) return;
    setA((prev) => {
      const next = { ...prev };
      const title = (pf.target_job_title || pf.current_title || '').trim();
      if (!prev.otherJob && prev.occupations.length === 0 && title) {
        if (KNOWN.has(title.toLowerCase())) next.occupations = canonical([title]);
        else next.otherJob = title;
      }
      const cc = (pf.preferred_countries?.[0] ?? '').toUpperCase();
      if (!prev.country && COUNTRY_CODES.has(cc)) {
        next.country = cc;
        if (!langsTouched) next.languages = defaultLanguages(cc);
      }
      return next;
    });
  }

  async function onFile(file: File) {
    const invalid = validateCvFile(file);
    if (invalid) {
      setCv({ kind: 'error', message: invalid });
      return;
    }
    setCv({ kind: 'uploading', name: file.name });
    try {
      const res = await uploadCV(file);
      setCv({ kind: 'done', name: file.name });
      setErrors({});
      prefillFrom(res.profile_fields);
      if (!res.profile_fields && res.structure_job_id) {
        // Reading runs in the background: prefill when it lands, if soon.
        const doc = await waitForCVStructure(res.structure_job_id, { timeoutMs: 20_000 });
        prefillFrom(doc?.profile_fields);
      }
    } catch (e) {
      setCv({
        kind: 'error',
        message: `${file.name}: ${uploadErrorMessage(e).text} You can skip the CV.`,
      });
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (step === 1) {
      if (a.occupations.length === 0 && !a.otherJob.trim()) {
        setErrors({ job: c('job.error') });
        document.getElementById(ids.other)?.focus();
        return;
      }
      setErrors({});
      go(2);
      return;
    }
    if (step === 2) {
      if (!a.country) {
        setErrors({ country: c('place.countryError') });
        document.getElementById(ids.country)?.focus();
        return;
      }
      setErrors({});
      go(3);
      return;
    }
    if (a.phone.trim() && !looksLikePhone(a.phone)) {
      setErrors({ phone: c('when.phoneError') });
      document.getElementById(ids.phone)?.focus();
      return;
    }
    setErrors({});
    onFinish(a);
  }

  const label = step === 1 ? c('step.job') : step === 2 ? c('step.place') : c('step.when');
  const uploading = cv.kind === 'uploading';

  return (
    <form
      noValidate
      onSubmit={submit}
      className="flex flex-col gap-6"
      aria-label="Tell us the job you want"
      data-step={step}
    >
      <StepProgress step={step} total={3} label={label} />

      {step === 1 && (
        <>
          <fieldset className="flex flex-col gap-3">
            <legend className="mb-1">
              <h2
                ref={headingRef}
                tabIndex={-1}
                className="text-2xl font-bold text-main outline-none sm:text-3xl"
              >
                {c('job.title')}
              </h2>
              <p className="mt-1 text-secondary">
                {c('job.lead')}{' '}
                <a href="#cv-shortcut" className="link">
                  {c('cv.shortcut')}
                </a>
              </p>
            </legend>
            <ul className="grid grid-cols-2 gap-2 sm:grid-cols-3" aria-label={c('job.title')}>
              {OCCUPATIONS.map((o) => {
                const on = a.occupations.includes(o.label);
                return (
                  <li key={o.label}>
                    <button
                      type="button"
                      aria-pressed={on}
                      data-occupation={o.label}
                      onClick={() => togglePick(o.label)}
                      className={`flex min-h-[3.25rem] w-full flex-col items-start justify-center rounded-xl border-[1.5px] px-3 py-2 text-left transition-colors ${
                        on
                          ? 'border-brand bg-brand-soft'
                          : 'border-muted bg-surface active:bg-surface-muted'
                      }`}
                    >
                      <span className="flex w-full items-center justify-between gap-1 font-semibold leading-tight text-main">
                        {o.label}
                        {on && (
                          <span aria-hidden="true" className="text-brand-ink">
                            ✓
                          </span>
                        )}
                      </span>
                      <span className="text-xs leading-tight text-secondary" lang="sw">
                        {o.sw}
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          </fieldset>
          <div>
            <label htmlFor={ids.other} className="field-label">
              {c('job.other')} <span className="font-normal text-secondary">({c('optional')})</span>
            </label>
            <input
              id={ids.other}
              className="input-field"
              value={a.otherJob}
              onChange={(e) => {
                setErrors({});
                set({ otherJob: e.target.value });
              }}
              placeholder={c('job.otherHint')}
              autoComplete="organization-title"
              enterKeyHint="next"
              maxLength={80}
              aria-invalid={errors.job ? true : undefined}
              aria-describedby={errors.job ? `${ids.other}-err` : undefined}
            />
          </div>
          {errors.job && (
            <p id={`${ids.other}-err`} className="field-error -mt-3" role="alert">
              {errors.job}
            </p>
          )}
          <div id="cv-shortcut" className="scroll-mt-28 rounded-xl bg-surface-muted p-4">
            <p className="font-semibold text-main">{c('cv.title')}</p>
            <p className="mb-3 text-sm text-secondary">{c('cv.lead')}</p>
            <CvUploadZone state={cv} onFile={(f) => void onFile(f)} optionalNote={c('optional')} />
          </div>
        </>
      )}

      {step === 2 && (
        <>
          <h2
            ref={headingRef}
            tabIndex={-1}
            className="text-2xl font-bold text-main outline-none sm:text-3xl"
          >
            {c('place.title')}
          </h2>
          <div>
            <label htmlFor={ids.country} className="field-label">
              {c('place.country')}
            </label>
            <select
              id={ids.country}
              className="input-field"
              value={a.country}
              onChange={(e) => setCountry(e.target.value)}
              aria-invalid={errors.country ? true : undefined}
              aria-describedby={errors.country ? `${ids.country}-err` : undefined}
            >
              <option value="">{c('place.countryChoose')}</option>
              {ONBOARDING_COUNTRIES.map((x) => (
                <option key={x.code} value={x.code}>
                  {x.name}
                </option>
              ))}
            </select>
            {errors.country && (
              <p id={`${ids.country}-err`} className="field-error" role="alert">
                {errors.country}
              </p>
            )}
          </div>
          <div>
            <label htmlFor={ids.town} className="field-label">
              {c('place.town')}{' '}
              <span className="font-normal text-secondary">({c('optional')})</span>
            </label>
            <input
              id={ids.town}
              className="input-field"
              value={a.town}
              onChange={(e) => set({ town: e.target.value })}
              placeholder={c('place.townHint')}
              autoComplete="address-level2"
              maxLength={80}
            />
          </div>
          <fieldset>
            <legend className="field-label">{c('place.languages')}</legend>
            <div className="flex flex-wrap gap-2">
              {LANGUAGES.map((l) => {
                const on = a.languages.includes(l.code);
                return (
                  <button
                    key={l.code}
                    type="button"
                    aria-pressed={on}
                    data-language={l.code}
                    onClick={() => {
                      setLangsTouched(true);
                      const next = on
                        ? a.languages.filter((x) => x !== l.code)
                        : [...a.languages, l.code];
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
            </div>
          </fieldset>
        </>
      )}

      {step === 3 && (
        <>
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-2">
              <h2
                ref={headingRef}
                tabIndex={-1}
                className="text-2xl font-bold text-main outline-none sm:text-3xl"
              >
                {c('when.title')}
              </h2>
            </legend>
            {AVAILABILITY.map((v) => (
              <label
                key={v}
                className={`flex min-h-[3.25rem] cursor-pointer items-center gap-3 rounded-xl border-[1.5px] px-4 ${
                  a.availability === v ? 'border-brand bg-brand-soft' : 'border-muted bg-surface'
                }`}
              >
                <input
                  type="radio"
                  name="availability"
                  value={v}
                  checked={a.availability === v}
                  onChange={() => set({ availability: v })}
                  className="h-5 w-5 accent-brand"
                />
                <span className="font-semibold text-main">{c(`when.${v}`)}</span>
              </label>
            ))}
          </fieldset>
          <div>
            <label htmlFor={ids.phone} className="field-label">
              {c('when.phone')}{' '}
              <span className="font-normal text-secondary">({c('optional')})</span>
            </label>
            <input
              id={ids.phone}
              className="input-field"
              type="tel"
              inputMode="tel"
              autoComplete="tel"
              value={a.phone}
              onChange={(e) => {
                setErrors({});
                set({ phone: e.target.value });
              }}
              placeholder="+254 7…"
              maxLength={24}
              aria-invalid={errors.phone ? true : undefined}
              aria-describedby={`${ids.phone}-hint${errors.phone ? ` ${ids.phone}-err` : ''}`}
            />
            <p id={`${ids.phone}-hint`} className="mt-1 text-sm text-secondary">
              {c('when.phoneHint')}
            </p>
            {errors.phone && (
              <p id={`${ids.phone}-err`} className="field-error" role="alert">
                {errors.phone}
              </p>
            )}
          </div>
          <label htmlFor={ids.wa} className="flex min-h-[2.75rem] items-center gap-3">
            <input
              id={ids.wa}
              type="checkbox"
              checked={a.whatsapp}
              onChange={(e) => set({ whatsapp: e.target.checked })}
              className="h-5 w-5 accent-brand"
            />
            <span className="text-main">{c('when.whatsapp')}</span>
          </label>
        </>
      )}

      {error}

      <div className="sticky bottom-0 -mx-gutter flex flex-col gap-3 border-t border-muted bg-surface px-gutter py-3 sm:static sm:mx-0 sm:border-0 sm:bg-transparent sm:px-0 sm:py-0">
        <div className="flex items-center gap-3">
          {step > 1 && (
            // A text button: the main action keeps the room on a 320 px phone.
            <button
              type="button"
              className="link shrink-0 px-2 py-3 font-semibold"
              disabled={busy}
              onClick={() => setStep((s) => (s > 1 ? ((s - 1) as Step) : s))}
            >
              {c('back')}
            </button>
          )}
          <Button
            type="submit"
            size="lg"
            block
            loading={busy}
            disabled={uploading || busy}
            data-testid={step === 3 ? 'basics-finish' : 'basics-next'}
          >
            {busy ? c('saving') : step === 3 ? c('finish') : c('next')}
          </Button>
        </div>
        {step === 1 && onPreferChat && (
          <button type="button" className="link self-center text-sm" onClick={onPreferChat}>
            {c('preferChat')}
          </button>
        )}
      </div>
    </form>
  );
}
