import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Button } from '@/components/ui/Button';
import { REMOTE_ONLY, allCountries, onboardingCountryName } from '@/constants/countries';
import { MAX_OCCUPATIONS, isEmploymentType, looksLikePhone } from '@/onboarding/basics';
import {
  SIMPLE_COPY as c,
  allowsRemote,
  simpleSteps,
  type LiveInAnswer,
  type SimpleAnswers,
  type SimpleStep,
  type YearsAnswer,
  type YesNo,
} from '@/onboarding/simplePath';
import { usePhoneReader } from '@/onboarding/usePhoneReader';
import { useVisitorCountry } from '@/utils/visitorCountry';
import { BigChoice, type BigChoiceOption } from './BigChoice';
import { CountryPicker } from './CountryPicker';
import { LanguagePicker } from './LanguagePicker';
import { OccupationPicker } from './OccupationPicker';

const OTHER_COUNTRY = '__other__';

/** A number that says its own country ("+254 …", "00254 …"). */
function isInternational(phone: string): boolean {
  return /^(\(?\s*\+|00)/.test(phone.trim());
}

function flag(code: string): string {
  return String.fromCodePoint(...[...code.toUpperCase()].map((ch) => 0x1f1a5 + ch.charCodeAt(0)));
}

const YEARS: BigChoiceOption<Exclude<YearsAnswer, ''>>[] = [
  { value: 'lt1', label: c.yearsLt1, icon: '🌱' },
  { value: '1to2', label: c.years1to2, icon: '🌿' },
  { value: '3to5', label: c.years3to5, icon: '🌳' },
  { value: 'gt5', label: c.yearsGt5, icon: '⭐' },
];
const LIVE_IN: BigChoiceOption<Exclude<LiveInAnswer, ''>>[] = [
  { value: 'yes', label: c.liveInYes, icon: '🛏️' },
  { value: 'no', label: c.liveInNo, icon: '🚶' },
  { value: 'either', label: c.liveInEither, icon: '👍' },
];
const YES_NO: BigChoiceOption<Exclude<YesNo, ''>>[] = [
  { value: 'yes', label: c.yes, icon: '✅' },
  { value: 'no', label: c.no, icon: '❌' },
];

/**
 * The no-CV onboarding: one plain question per screen. Single-answer
 * questions move on as soon as an answer is tapped; the job, town and phone
 * screens have a Next button. Back goes one screen back (from the first
 * screen, to the "Do you have a CV?" choice). The parent saves the answers.
 */
export function SimplePath({
  initial,
  busy = false,
  error,
  onStep,
  onFinish,
  onBackToStart,
}: {
  initial: SimpleAnswers;
  busy?: boolean;
  error?: ReactNode;
  /** Autosave: the answers so far, on every screen change. */
  onStep?: (answers: SimpleAnswers) => void;
  onFinish: (answers: SimpleAnswers) => void;
  onBackToStart?: () => void;
}) {
  const [a, setA] = useState<SimpleAnswers>(initial);
  const [index, setIndex] = useState(0);
  const [otherOpen, setOtherOpen] = useState(Boolean(initial.otherJob));
  // The country the seeker is in is one tap; any other is found by name.
  const visitor = useVisitorCountry();
  const [otherCountry, setOtherCountry] = useState(false);
  const countrySearch =
    otherCountry ||
    !visitor ||
    (Boolean(a.country) && a.country !== REMOTE_ONLY && a.country !== visitor);
  // Shown with the number, so a phone from elsewhere is one change away.
  const phoneCountry = a.phoneCountry || visitor;
  const { read, load } = usePhoneReader();
  const fullPhone = read?.(a.phone, phoneCountry) ?? null;
  const [checking, setChecking] = useState(false);
  // The country was suggested, not chosen, and the number is no mobile there:
  // it may well be a mobile from somewhere else.
  const unsureCountry =
    !a.phoneCountry &&
    !isInternational(a.phone) &&
    fullPhone !== null &&
    fullPhone.country === phoneCountry &&
    !fullPhone.mobile;
  const [searching, setSearching] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const ids = {
    other: useId(),
    country: useId(),
    town: useId(),
    phone: useId(),
    phoneCountry: useId(),
    fullPhone: useId(),
    confirm: useId(),
    confirmText: useId(),
    wa: useId(),
    err: useId(),
  };
  // The first question gets focus too, so a screen reader starts there.
  useEffect(() => {
    requestAnimationFrame(() => headingRef.current?.focus());
  }, []);

  const steps = simpleSteps(a);
  const step: SimpleStep = steps[Math.min(index, steps.length - 1)]!;
  const last = index >= steps.length - 1;

  function focusHeading() {
    requestAnimationFrame(() => headingRef.current?.focus());
  }

  function goTo(next: number, answers: SimpleAnswers = a) {
    setErr(null);
    onStep?.(answers);
    setIndex(next);
    focusHeading();
  }

  function advance(answers: SimpleAnswers = a) {
    if (index >= simpleSteps(answers).length - 1) {
      onStep?.(answers);
      onFinish(answers);
      return;
    }
    goTo(index + 1, answers);
  }

  /** A single-answer screen: record the answer and move on. */
  function pick(patch: Partial<SimpleAnswers>) {
    const next = { ...a, ...patch };
    setA(next);
    advance(next);
  }

  function back() {
    if (index === 0) {
      onBackToStart?.();
      return;
    }
    goTo(index - 1);
  }

  function togglePick(label: string) {
    const on = a.occupations.includes(label);
    if (!on && a.occupations.length >= MAX_OCCUPATIONS) {
      setErr(c.jobMax);
      return;
    }
    setErr(null);
    setA({
      ...a,
      occupations: on ? a.occupations.filter((x) => x !== label) : [...a.occupations, label],
    });
  }

  function phoneFault() {
    setErr(phoneCountry ? c.phoneErrorIn(onboardingCountryName(phoneCountry)) : c.phoneError);
    document.getElementById(ids.phone)?.focus();
  }

  /** Finish with the number as shown; one typed in full ("+254 …") shows itself. */
  function sendPhone() {
    advance({
      ...a,
      phone: fullPhone?.e164 ?? a.phone.trim(),
      phoneCountry: phoneCountry || fullPhone?.country || '',
    });
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    if (busy || checking) return;
    if (step === 'job') {
      const typed = otherOpen ? a.otherJob.trim() : '';
      if (a.occupations.length === 0 && !typed) {
        setErr(c.jobError);
        if (otherOpen) document.getElementById(ids.other)?.focus();
        return;
      }
      if (a.occupations.length === 0 && isEmploymentType(typed)) {
        setErr(c.jobNotType);
        document.getElementById(ids.other)?.focus();
        return;
      }
      const next = { ...a, otherJob: typed };
      setA(next);
      advance(next);
      return;
    }
    if (step === 'country') {
      if (searching) return;
      if (!a.country) {
        setErr(c.countryError);
        return;
      }
      advance();
      return;
    }
    if (step === 'phone') {
      const typed = a.phone.trim();
      if (!typed) {
        advance();
        return;
      }
      const international = isInternational(typed);
      if (!phoneCountry && !international) {
        setErr(c.phoneCountryError);
        document.getElementById(ids.phoneCountry)?.focus();
        return;
      }
      if (!looksLikePhone(typed)) {
        phoneFault();
        return;
      }
      if (!read && !international) {
        // Nothing local goes out unread: show the full number, then finish.
        setChecking(true);
        void load().then((r) => {
          setChecking(false);
          if (!r) {
            setErr(c.phoneNotChecked);
            document.getElementById(ids.phone)?.focus();
          } else if (r(typed, phoneCountry)) setErr(c.phoneCheck);
          else phoneFault();
        });
        return;
      }
      if (read && !fullPhone) {
        phoneFault();
        return;
      }
      if (unsureCountry) {
        setErr(null);
        document.getElementById(ids.confirm)?.focus();
        return;
      }
      sendPhone();
      return;
    }
    advance();
  }

  const remote = allowsRemote(a.occupations);
  const countryOptions: BigChoiceOption<string>[] = [
    { value: visitor, label: onboardingCountryName(visitor), icon: flag(visitor) },
    ...(remote ? [{ value: REMOTE_ONLY, label: c.countryRemote, icon: '🏡' }] : []),
    { value: OTHER_COUNTRY, label: c.countryOther, icon: '🌍' },
  ];

  const heading = (text: string, lead?: string) => (
    <div>
      <h2
        ref={headingRef}
        tabIndex={-1}
        className="text-2xl font-bold leading-tight text-main outline-none sm:text-3xl"
      >
        {text}
      </h2>
      {lead && <p className="mt-1 text-secondary">{lead}</p>}
    </div>
  );

  const errNote = err && (
    <p id={ids.err} className="field-error" role="alert" data-testid="simple-error">
      {err}
    </p>
  );

  // Screens with a typed answer or several picks need a Next button; the
  // single-answer ones move on when tapped.
  const needsNext =
    step === 'job' ||
    step === 'town' ||
    step === 'languages' ||
    step === 'phone' ||
    (step === 'country' && (countrySearch || Boolean(a.country)));

  return (
    <form
      noValidate
      onSubmit={submit}
      className="flex flex-col gap-5"
      aria-label="Tell us about your work"
      data-step={step}
      data-testid="simple-path"
    >
      <div className="flex items-center justify-between gap-3">
        <button
          type="button"
          className="link -ml-2 min-h-[2.75rem] px-2 font-semibold"
          onClick={back}
          disabled={busy}
          data-testid="simple-back"
        >
          ← {c.back}
        </button>
        <p className="text-sm font-semibold text-brand-ink" aria-live="polite">
          {index + 1} of {steps.length}
        </p>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-surface-muted" aria-hidden="true">
        <div
          className="h-full rounded-full bg-brand transition-[width]"
          style={{ width: `${Math.round(((index + 1) / steps.length) * 100)}%` }}
        />
      </div>

      {step === 'job' && (
        <>
          {heading(c.jobTitle, c.jobLead)}
          <OccupationPicker selected={a.occupations} onToggle={togglePick} label={c.jobTitle} />
          {otherOpen ? (
            <div>
              <label htmlFor={ids.other} className="field-label">
                {c.jobOtherLabel}
              </label>
              <input
                id={ids.other}
                className="input-field"
                value={a.otherJob}
                onChange={(e) => {
                  setErr(null);
                  setA({ ...a, otherJob: e.target.value });
                }}
                placeholder={c.jobOtherHint}
                autoComplete="organization-title"
                enterKeyHint="next"
                maxLength={80}
                aria-invalid={err ? true : undefined}
                aria-describedby={err ? ids.err : undefined}
              />
            </div>
          ) : (
            <button
              type="button"
              className="flex min-h-[3.5rem] w-full items-center gap-3 rounded-xl border-[1.5px] border-dashed border-muted-strong bg-surface px-3 text-left font-semibold text-main"
              onClick={() => {
                setOtherOpen(true);
                requestAnimationFrame(() => document.getElementById(ids.other)?.focus());
              }}
              data-testid="other-job"
            >
              <span aria-hidden="true" className="text-2xl leading-none">
                ✏️
              </span>
              {c.jobOther}
            </button>
          )}
        </>
      )}

      {step === 'years' && (
        <>
          {heading(c.yearsTitle)}
          <BigChoice
            label={c.yearsTitle}
            options={YEARS}
            value={a.years}
            onPick={(years) => pick({ years })}
          />
        </>
      )}

      {step === 'live_in' && (
        <>
          {heading(c.liveInTitle)}
          <BigChoice
            label={c.liveInTitle}
            options={LIVE_IN}
            value={a.liveIn}
            onPick={(liveIn) => pick({ liveIn })}
          />
        </>
      )}

      {step === 'licence' && (
        <>
          {heading(c.licenceTitle)}
          <BigChoice
            label={c.licenceTitle}
            options={YES_NO}
            value={a.licence}
            onPick={(licence) => pick({ licence })}
          />
        </>
      )}

      {step === 'motorbike' && (
        <>
          {heading(c.motorbikeTitle)}
          <BigChoice
            label={c.motorbikeTitle}
            options={YES_NO}
            value={a.motorbike}
            onPick={(motorbike) => pick({ motorbike })}
          />
        </>
      )}

      {step === 'country' && (
        <>
          {heading(c.countryTitle)}
          {countrySearch ? (
            <div>
              <label htmlFor={ids.country} className="field-label">
                {c.countryLabel}
              </label>
              <CountryPicker
                id={ids.country}
                value={a.country}
                allowRemote={remote}
                onChange={(country) => {
                  setErr(null);
                  setA({ ...a, country });
                }}
                chooseLabel={c.countryChoose}
                startSearching
                onSearchingChange={setSearching}
              />
              {visitor && (
                <button
                  type="button"
                  className="link mt-3 min-h-[2.75rem] text-sm"
                  onClick={() => {
                    setOtherCountry(false);
                    setA({ ...a, country: '' });
                  }}
                >
                  Back to {onboardingCountryName(visitor)}
                </button>
              )}
            </div>
          ) : (
            <BigChoice
              label={c.countryTitle}
              options={countryOptions}
              value={a.country}
              testId="country-choices"
              onPick={(country) => {
                if (country === OTHER_COUNTRY) {
                  setOtherCountry(true);
                  setA({ ...a, country: '' });
                  return;
                }
                pick({ country });
              }}
            />
          )}
        </>
      )}

      {step === 'town' && (
        <>
          {heading(c.townTitle, c.townLead)}
          <div>
            <label htmlFor={ids.town} className="field-label">
              {c.townLabel}
            </label>
            <input
              id={ids.town}
              className="input-field"
              value={a.town}
              onChange={(e) => setA({ ...a, town: e.target.value })}
              placeholder={c.townHint}
              autoComplete="address-level2"
              enterKeyHint="next"
              maxLength={80}
            />
          </div>
        </>
      )}

      {step === 'languages' && (
        <>
          {heading(c.languagesTitle, c.languagesLead)}
          <LanguagePicker
            label={c.languagesTitle}
            hideLabel
            value={a.languages}
            onChange={(languages) => setA({ ...a, languages })}
            country={a.country === REMOTE_ONLY ? '' : a.country}
          />
        </>
      )}

      {step === 'phone' && (
        <>
          {heading(c.phoneTitle, c.phoneLead)}
          <div>
            <label htmlFor={ids.phoneCountry} className="field-label">
              {c.phoneCountryLabel}
            </label>
            <select
              id={ids.phoneCountry}
              className="input-field"
              value={phoneCountry}
              onChange={(e) => {
                setErr(null);
                setA({ ...a, phoneCountry: e.target.value });
              }}
              aria-invalid={err === c.phoneCountryError ? true : undefined}
              aria-describedby={err === c.phoneCountryError ? ids.err : undefined}
            >
              <option value="">{c.countryChoose}</option>
              {allCountries().map((x) => (
                <option key={x.code} value={x.code}>
                  {x.name}
                </option>
              ))}
            </select>
          </div>
          <div>
            <label htmlFor={ids.phone} className="field-label">
              {c.phoneLabel}
            </label>
            <input
              id={ids.phone}
              className="input-field"
              type="tel"
              inputMode="tel"
              autoComplete="tel"
              value={a.phone}
              onChange={(e) => {
                setErr(null);
                setA({ ...a, phone: e.target.value });
              }}
              maxLength={24}
              aria-invalid={err && err !== c.phoneCountryError ? true : undefined}
              aria-describedby={err ? `${ids.err} ${ids.fullPhone}` : ids.fullPhone}
            />
            <p
              id={ids.fullPhone}
              className="mt-2 min-h-[1.5rem] font-semibold text-main"
              aria-live="polite"
              data-testid="full-phone"
            >
              {fullPhone &&
                c.phoneFull(fullPhone.display, onboardingCountryName(fullPhone.country))}
            </p>
            {unsureCountry && (
              <div
                className="mt-2 flex flex-wrap items-center gap-3 rounded-xl border border-muted bg-surface-muted p-3"
                role="group"
                aria-labelledby={ids.confirmText}
                data-testid="confirm-phone-country"
              >
                <p id={ids.confirmText} className="w-full font-semibold text-main">
                  {c.phoneConfirm(onboardingCountryName(phoneCountry))}
                </p>
                <Button id={ids.confirm} type="button" onClick={sendPhone} disabled={busy}>
                  {c.phoneConfirmYes}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  onClick={() => document.getElementById(ids.phoneCountry)?.focus()}
                >
                  {c.phoneConfirmNo}
                </Button>
              </div>
            )}
          </div>
          <label htmlFor={ids.wa} className="flex min-h-[2.75rem] items-center gap-3">
            <input
              id={ids.wa}
              type="checkbox"
              checked={a.whatsapp}
              onChange={(e) => setA({ ...a, whatsapp: e.target.checked })}
              className="h-6 w-6 accent-brand"
            />
            <span className="text-main">{c.whatsapp}</span>
          </label>
        </>
      )}

      {errNote}
      {error}

      {needsNext && (
        <div className="sticky bottom-0 -mx-gutter flex flex-col gap-2 border-t border-muted bg-surface px-gutter py-3 sm:static sm:mx-0 sm:border-0 sm:bg-transparent sm:px-0 sm:py-0">
          <Button
            type="submit"
            size="lg"
            block
            loading={busy || checking}
            disabled={busy || checking || (step === 'country' && searching)}
            data-testid={last ? 'simple-finish' : 'simple-next'}
          >
            {busy ? c.saving : last ? c.finish : c.next}
          </Button>
          {(step === 'town' || step === 'languages' || step === 'phone') && !busy && (
            <button
              type="button"
              className="link min-h-[2.75rem] self-center text-sm"
              data-testid="simple-skip"
              onClick={() => {
                const cleared =
                  step === 'town'
                    ? { ...a, town: '' }
                    : step === 'languages'
                      ? { ...a, languages: [] }
                      : { ...a, phone: '', whatsapp: false };
                setA(cleared);
                advance(cleared);
              }}
            >
              {c.skip}
            </button>
          )}
        </div>
      )}
    </form>
  );
}
