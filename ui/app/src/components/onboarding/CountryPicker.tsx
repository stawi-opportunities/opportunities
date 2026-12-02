import { useId, useMemo, useState } from 'react';
import { EAST_AFRICA, REMOTE_ONLY, REST_OF_AFRICA, otherCountries } from '@/constants/countries';

const OTHER = '__other__';
const AFRICA = new Set([...EAST_AFRICA, ...REST_OF_AFRICA].map((c) => c.code));
const MAX_RESULTS = 8;

function norm(s: string): string {
  return s.normalize('NFD').replace(/[̀-ͯ]/g, '').toLowerCase();
}

/**
 * Country choice built for a cheap phone: a native select (the phone's own
 * full-screen list) with East Africa first, the rest of Africa, "Remote
 * only", and "Other country…" which opens a search over every other
 * country. A country outside Africa shows as the selected "other" with a
 * Change link.
 */
export function CountryPicker({
  id,
  value,
  onChange,
  invalid,
  describedBy,
  chooseLabel,
  onSearchingChange,
  allowRemote = true,
}: {
  /** Offer "Remote (anywhere)" (a seeker's choice; a job post has a place). */
  allowRemote?: boolean;
  /** The "other country" search is open (no country picked from it yet). */
  onSearchingChange?: (open: boolean) => void;
  id: string;
  value: string;
  onChange: (code: string) => void;
  invalid?: boolean;
  describedBy?: string;
  chooseLabel: string;
}) {
  const searchId = useId();
  const isOther = Boolean(value) && value !== REMOTE_ONLY && !AFRICA.has(value);
  const [searching, setSearchingState] = useState(false);
  const setSearching = (open: boolean) => {
    setSearchingState(open);
    onSearchingChange?.(open);
  };
  const [q, setQ] = useState('');
  const others = useMemo(() => otherCountries(), []);
  const results = useMemo(() => {
    const n = norm(q.trim());
    if (!n) return others.slice(0, MAX_RESULTS);
    return others
      .filter((c) => norm(c.name).includes(n) || c.code.toLowerCase() === n)
      .slice(0, MAX_RESULTS);
  }, [q, others]);
  const otherName = isOther ? (others.find((c) => c.code === value)?.name ?? value) : '';
  const selectValue = searching || isOther ? OTHER : value;

  return (
    <div className="flex flex-col gap-2">
      <select
        id={id}
        className="input-field"
        value={selectValue}
        onChange={(e) => {
          const v = e.target.value;
          if (v === OTHER) {
            setSearching(true);
            setQ('');
            return;
          }
          setSearching(false);
          onChange(v);
        }}
        aria-invalid={invalid ? true : undefined}
        aria-describedby={describedBy}
      >
        <option value="">{chooseLabel}</option>
        <optgroup label="East Africa">
          {EAST_AFRICA.map((c) => (
            <option key={c.code} value={c.code}>
              {c.name}
            </option>
          ))}
        </optgroup>
        <optgroup label="Rest of Africa">
          {REST_OF_AFRICA.map((c) => (
            <option key={c.code} value={c.code}>
              {c.name}
            </option>
          ))}
        </optgroup>
        <optgroup label="More">
          {allowRemote && <option value={REMOTE_ONLY}>Remote (anywhere)</option>}
          <option value={OTHER}>
            {isOther ? `Other country: ${otherName}` : 'Other country…'}
          </option>
        </optgroup>
      </select>

      {isOther && !searching && (
        <button
          type="button"
          className="link self-start text-sm"
          onClick={() => {
            setSearching(true);
            setQ('');
          }}
        >
          Change country
        </button>
      )}

      {searching && (
        <div className="rounded-xl border border-muted bg-surface p-3">
          <label htmlFor={searchId} className="field-label">
            Search countries
          </label>
          <input
            id={searchId}
            type="search"
            className="input-field"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Type a country name"
            autoComplete="off"
            enterKeyHint="search"
            autoFocus
            onKeyDown={(e) => {
              if (e.key === 'Escape') setSearching(false);
              if (e.key === 'Enter') {
                e.preventDefault();
                if (results[0]) {
                  onChange(results[0].code);
                  setSearching(false);
                }
              }
            }}
          />
          <ul className="mt-2 flex flex-col" aria-label="Matching countries">
            {results.map((c) => (
              <li key={c.code}>
                <button
                  type="button"
                  data-country={c.code}
                  className={`flex min-h-[2.75rem] w-full items-center rounded-lg px-3 text-left ${
                    c.code === value ? 'bg-brand-soft font-semibold' : 'active:bg-surface-muted'
                  }`}
                  onClick={() => {
                    onChange(c.code);
                    setSearching(false);
                  }}
                >
                  {c.name}
                </button>
              </li>
            ))}
            {results.length === 0 && (
              <li className="px-3 py-2 text-sm text-secondary">No country matches “{q}”.</li>
            )}
          </ul>
        </div>
      )}
    </div>
  );
}
