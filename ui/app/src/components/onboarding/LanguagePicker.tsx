import { LANGUAGES, languageCodes, spokenLanguages } from '@/onboarding/basics';
import { baseTag } from '@/utils/locale';
import { useVisitorCountry } from '@/utils/visitorCountry';

/**
 * The languages someone works in: English and the languages of their country
 * (the one they are in, the one they want to work in, their browser's) are
 * one tap each, the rest are in "Add a language". A suggestion is never
 * selected for them: a job that asks for a language matches only people who
 * said they have it.
 */
export function LanguagePicker({
  value,
  onChange,
  country = '',
  label,
  hint,
}: {
  /** Selected codes; never empty (English is the last to stay). */
  value: string[];
  onChange: (codes: string[]) => void;
  /** Where they want to work (ISO-2), '' when not chosen. */
  country?: string;
  label: string;
  hint?: string;
}) {
  const visitor = useVisitorCountry();
  const likely = new Set([
    'en',
    ...spokenLanguages(visitor),
    ...spokenLanguages(country),
    ...languageCodes(navigator.languages.map(baseTag)),
    ...value,
  ]);
  const shown = LANGUAGES.filter((l) => likely.has(l.code));
  const rest = LANGUAGES.filter((l) => !likely.has(l.code));

  return (
    <fieldset>
      <legend className="field-label">{label}</legend>
      {hint && <p className="mb-2 text-sm text-secondary">{hint}</p>}
      <div className="flex flex-wrap gap-2">
        {shown.map((l) => {
          const on = value.includes(l.code);
          return (
            <button
              key={l.code}
              type="button"
              aria-pressed={on}
              onClick={() => {
                const next = on ? value.filter((x) => x !== l.code) : [...value, l.code];
                onChange(next.length ? next : ['en']);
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
          onChange={(e) => e.target.value && onChange([...value, e.target.value])}
        >
          <option value="">Add a language</option>
          {rest.map((l) => (
            <option key={l.code} value={l.code}>
              {l.label}
            </option>
          ))}
        </select>
      </div>
    </fieldset>
  );
}

/**
 * One-tap "+ Kiswahili" buttons for a language list kept as free text: the
 * languages of the person's country they have not listed yet.
 */
export function LanguageSuggestions({
  value,
  onAdd,
  countries,
}: {
  value: readonly string[];
  onAdd: (label: string) => void;
  countries: readonly string[];
}) {
  const visitor = useVisitorCountry();
  const have = languageCodes(value);
  const codes = [visitor, ...countries].flatMap(spokenLanguages);
  const missing = LANGUAGES.filter((l) => codes.includes(l.code) && !have.includes(l.code));
  if (!missing.length) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-2" role="group" aria-label="Languages to add">
      {missing.map((l) => (
        <button
          key={l.code}
          type="button"
          className="min-h-[2.75rem] rounded-full border-[1.5px] border-muted px-4 text-sm font-semibold text-secondary"
          onClick={() => onAdd(l.label)}
        >
          + {l.label}
        </button>
      ))}
    </div>
  );
}
