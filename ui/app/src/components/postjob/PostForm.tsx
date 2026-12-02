import { useId, useMemo, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Button } from '@/components/ui/Button';
import { CountryPicker } from '@/components/onboarding/CountryPicker';
import { OccupationPicker } from '@/components/onboarding/OccupationPicker';
import type { PostingConfig } from '@/api/posts';
import { postCopy as c } from '@/postjob/copy';
import {
  CONTACT_METHODS,
  PAY_PERIODS,
  leakWarning,
  prettyPhone,
  startBounds,
  validate,
  type FieldName,
  type FormErrors,
  type PostForm as Form,
} from '@/postjob/form';

/** Order the fields appear in, so the first error gets focus. */
const ORDER: FieldName[] = [
  'job',
  'town',
  'country',
  'pay',
  'description',
  'contactPhone',
  'startDate',
  'businessName',
];

/**
 * One screen, top to bottom in the order a household thinks of it: the
 * job, where, pay, what it involves, how to reach them, when, how long to
 * show it. Every control is at least 48 px tall for a thumb on a 360 px
 * phone. Submitting calls `onSubmit`; server-side errors come back through
 * `serverErrors` / `formError`.
 */
export function PostForm({
  config,
  initial,
  mode,
  busy,
  serverErrors,
  formError,
  onSubmit,
  onCancel,
}: {
  config: PostingConfig;
  initial: Form;
  mode: 'create' | 'edit';
  busy: boolean;
  serverErrors?: FormErrors;
  formError?: string;
  onSubmit: (f: Form) => void;
  onCancel?: () => void;
}) {
  const [f, setF] = useState<Form>(initial);
  const [errors, setErrors] = useState<FormErrors>({});
  const [showBusiness, setShowBusiness] = useState(Boolean(initial.businessName));
  const id = useId();
  const ids = {
    job: `${id}-other`,
    town: `${id}-town`,
    country: `${id}-country`,
    pay: `${id}-paymin`,
    description: `${id}-desc`,
    contactPhone: `${id}-phone`,
    startDate: `${id}-start`,
    businessName: `${id}-biz`,
  } satisfies Record<FieldName, string>;
  const errorRef = useRef<HTMLParagraphElement | null>(null);
  const bounds = useMemo(() => startBounds(new Date()), []);

  const shown: FormErrors = { ...serverErrors, ...errors };
  const set = (patch: Partial<Form>, clear?: FieldName) => {
    setF((prev) => ({ ...prev, ...patch }));
    if (clear) setErrors((e) => ({ ...e, [clear]: undefined }));
  };
  const warning = leakWarning(f);
  const descLen = f.description.trim().length;

  function submit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    const errs = validate(f, config);
    setErrors(errs);
    const first = ORDER.find((k) => errs[k]);
    if (first) {
      document.getElementById(ids[first])?.focus();
      return;
    }
    onSubmit(f);
  }

  const err = (k: FieldName) =>
    shown[k] ? (
      <p id={`${ids[k]}-err`} className="field-error" role="alert">
        {shown[k]}
      </p>
    ) : null;
  const invalid = (k: FieldName) =>
    shown[k] ? { 'aria-invalid': true as const, 'aria-describedby': `${ids[k]}-err` } : {};

  return (
    <form
      noValidate
      onSubmit={submit}
      className="flex flex-col gap-8"
      aria-label={mode === 'edit' ? c('form.editTitle') : c('form.label')}
      data-testid="post-form"
    >
      <fieldset className="flex flex-col gap-3">
        <legend className="mb-1">
          <span className="text-xl font-bold text-main">{c('job.title')}</span>
          <span className="mt-0.5 block text-sm text-secondary">{c('job.lead')}</span>
        </legend>
        <OccupationPicker
          mode="single"
          label={c('job.title')}
          selected={f.occupation ? [f.occupation] : []}
          onToggle={(label) =>
            set({ occupation: f.occupation === label ? '' : label, otherJob: '' }, 'job')
          }
        />
        <div>
          <label htmlFor={ids.job} className="field-label">
            {c('job.other')}
          </label>
          <input
            id={ids.job}
            className="input-field"
            value={f.otherJob}
            onChange={(e) => set({ otherJob: e.target.value, occupation: '' }, 'job')}
            placeholder={c('job.otherHint')}
            maxLength={80}
            enterKeyHint="next"
            {...invalid('job')}
          />
          {err('job')}
        </div>
      </fieldset>

      <div className="grid gap-4 sm:grid-cols-2">
        <div>
          <label htmlFor={ids.town} className="field-label">
            {c('place.town')}
          </label>
          <input
            id={ids.town}
            className="input-field"
            value={f.town}
            onChange={(e) => set({ town: e.target.value }, 'town')}
            placeholder={c('place.townHint')}
            autoComplete="address-level2"
            maxLength={80}
            enterKeyHint="next"
            {...invalid('town')}
          />
          {err('town')}
        </div>
        <div>
          <label htmlFor={ids.country} className="field-label">
            {c('place.country')}
          </label>
          <CountryPicker
            id={ids.country}
            value={f.country}
            onChange={(code) => set({ country: code }, 'country')}
            chooseLabel={c('place.countryChoose')}
            allowRemote={false}
            invalid={Boolean(shown.country)}
            describedBy={shown.country ? `${ids.country}-err` : undefined}
          />
          {err('country')}
        </div>
      </div>

      <fieldset className="flex flex-col gap-2">
        <legend className="field-label">
          {c('pay.title')} <span className="font-normal text-secondary">({c('optional')})</span>
        </legend>
        <div className="grid grid-cols-2 gap-3">
          <div>
            <label htmlFor={ids.pay} className="mb-1 block text-sm text-secondary">
              {c('pay.min')}
            </label>
            <input
              id={ids.pay}
              className="input-field"
              inputMode="numeric"
              autoComplete="off"
              value={f.payMin}
              onChange={(e) => set({ payMin: e.target.value }, 'pay')}
              {...invalid('pay')}
            />
          </div>
          <div>
            <label htmlFor={`${ids.pay}-max`} className="mb-1 block text-sm text-secondary">
              {c('pay.max')}
            </label>
            <input
              id={`${ids.pay}-max`}
              className="input-field"
              inputMode="numeric"
              autoComplete="off"
              value={f.payMax}
              onChange={(e) => set({ payMax: e.target.value }, 'pay')}
              aria-invalid={shown.pay ? true : undefined}
            />
          </div>
        </div>
        <Choices
          label={c('pay.period')}
          value={f.payPeriod}
          options={PAY_PERIODS.map((p) => ({ value: p, label: c(`period.${p}`) }))}
          onChange={(v) => set({ payPeriod: v }, 'pay')}
          name="period"
        />
        <p className="field-hint">{c('pay.hint')}</p>
        {err('pay')}
      </fieldset>

      <div>
        <label htmlFor={ids.description} className="field-label text-xl font-bold">
          {c('desc.title')}
        </label>
        <p id={`${ids.description}-hint`} className="mb-2 text-sm text-secondary">
          {c('desc.hint')}
        </p>
        <textarea
          id={ids.description}
          className="input-field min-h-[9rem]"
          value={f.description}
          onChange={(e) => set({ description: e.target.value }, 'description')}
          maxLength={config.descriptionMax + 200}
          rows={5}
          aria-invalid={shown.description ? true : undefined}
          aria-describedby={[
            `${ids.description}-hint`,
            `${ids.description}-count`,
            shown.description ? `${ids.description}-err` : '',
            warning ? `${ids.description}-warn` : '',
          ]
            .filter(Boolean)
            .join(' ')}
        />
        <p
          id={`${ids.description}-count`}
          className={`mt-1 text-right text-sm ${
            descLen > config.descriptionMax || (descLen > 0 && descLen < config.descriptionMin)
              ? 'text-warning-ink'
              : 'text-secondary'
          }`}
          aria-live="polite"
        >
          {c('desc.count', { n: descLen, max: config.descriptionMax })}
        </p>
        {warning && !shown.description && (
          <p id={`${ids.description}-warn`} className="callout-warn mt-2" role="status">
            {warning}
          </p>
        )}
        {err('description')}
      </div>

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-1 text-xl font-bold text-main">{c('contact.title')}</legend>
        <Choices
          label={c('contact.title')}
          hideLabel
          value={f.contactMethod}
          options={CONTACT_METHODS.map((m) => ({ value: m, label: c(`contact.${m}`) }))}
          onChange={(v) => set({ contactMethod: v })}
          name="contact"
        />
        <div>
          <label htmlFor={ids.contactPhone} className="field-label">
            {c('contact.phone')}
          </label>
          {/* ph-no-capture: the verified numbers (option labels) stay out of
              analytics and session replay. */}
          <select
            id={ids.contactPhone}
            className="ph-no-capture input-field"
            value={f.contactPhone}
            onChange={(e) => set({ contactPhone: e.target.value }, 'contactPhone')}
            aria-describedby={[
              `${ids.contactPhone}-hint`,
              shown.contactPhone ? `${ids.contactPhone}-err` : '',
            ]
              .filter(Boolean)
              .join(' ')}
            aria-invalid={shown.contactPhone ? true : undefined}
          >
            {!config.verifiedPhones.includes(f.contactPhone) && <option value="">—</option>}
            {config.verifiedPhones.map((p) => (
              <option key={p} value={p}>
                {prettyPhone(p)}
              </option>
            ))}
          </select>
          <p id={`${ids.contactPhone}-hint`} className="field-hint">
            {c('contact.phoneHint')}
          </p>
          {err('contactPhone')}
        </div>
      </fieldset>

      <fieldset className="flex flex-col gap-3">
        <legend className="mb-1 text-xl font-bold text-main">{c('start.title')}</legend>
        <Choices
          label={c('start.title')}
          hideLabel
          value={f.startMode}
          options={[
            { value: 'asap', label: c('start.asap') },
            { value: 'date', label: c('start.date') },
          ]}
          onChange={(v) => set({ startMode: v }, 'startDate')}
          name="start"
        />
        {f.startMode === 'date' && (
          <div>
            <label htmlFor={ids.startDate} className="field-label">
              {c('start.pick')}
            </label>
            <input
              id={ids.startDate}
              type="date"
              className="input-field"
              min={bounds.min}
              max={bounds.max}
              value={f.startDate}
              onChange={(e) => set({ startDate: e.target.value }, 'startDate')}
              {...invalid('startDate')}
            />
            {err('startDate')}
          </div>
        )}
      </fieldset>

      {mode === 'create' && (
        <Choices
          label={c('run.title')}
          value={String(f.durationDays)}
          options={config.durationDays.map((d) => ({
            value: String(d),
            label: c('run.days', { n: d }),
          }))}
          onChange={(v) => set({ durationDays: Number(v) })}
          name="duration"
          big
        />
      )}

      <div>
        {!showBusiness ? (
          <button
            type="button"
            className="link min-h-[48px] text-left"
            aria-expanded="false"
            onClick={() => {
              setShowBusiness(true);
              requestAnimationFrame(() => document.getElementById(ids.businessName)?.focus());
            }}
          >
            {c('business.toggle')}
          </button>
        ) : (
          <div>
            <label htmlFor={ids.businessName} className="field-label">
              {c('business.name')}{' '}
              <span className="font-normal text-secondary">({c('optional')})</span>
            </label>
            <input
              id={ids.businessName}
              className="input-field"
              value={f.businessName}
              onChange={(e) => set({ businessName: e.target.value }, 'businessName')}
              placeholder={c('business.hint')}
              autoComplete="organization"
              maxLength={120}
              {...invalid('businessName')}
            />
            {err('businessName')}
          </div>
        )}
      </div>

      <div className="flex flex-col gap-3">
        {formError && (
          <p ref={errorRef} className="callout-danger" role="alert" data-testid="post-form-error">
            {formError}
          </p>
        )}
        {mode === 'create' && <p className="text-sm text-secondary">{c('form.review')}</p>}
        <Button type="submit" size="lg" block loading={busy}>
          {mode === 'edit'
            ? busy
              ? c('form.saving')
              : c('form.save')
            : busy
              ? c('form.submitting')
              : c('form.submit')}
        </Button>
        {onCancel && (
          <Button type="button" variant="ghost" block onClick={onCancel}>
            {c('form.cancel')}
          </Button>
        )}
      </div>
    </form>
  );
}

/** A row of big radio "pills": one choice, every option visible at once. */
export function Choices<T extends string>({
  label,
  hideLabel,
  value,
  options,
  onChange,
  name,
  big,
}: {
  label: string;
  hideLabel?: boolean;
  value: T | '';
  options: { value: T; label: ReactNode }[];
  onChange: (v: T) => void;
  name: string;
  big?: boolean;
}) {
  const id = useId();
  return (
    <div role="radiogroup" aria-labelledby={`${id}-l`} data-choices={name}>
      <p id={`${id}-l`} className={hideLabel ? 'sr-only' : 'field-label'}>
        {label}
      </p>
      <div className="flex flex-wrap gap-2">
        {options.map((o) => {
          const on = o.value === value;
          return (
            <button
              key={o.value}
              type="button"
              role="radio"
              aria-checked={on}
              onClick={() => onChange(o.value)}
              className={`chip min-h-[48px] px-5 text-base ${big ? 'flex-1 justify-center' : ''}`}
            >
              {o.label}
            </button>
          );
        })}
      </div>
    </div>
  );
}
