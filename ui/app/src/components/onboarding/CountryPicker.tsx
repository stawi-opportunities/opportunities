import { useEffect, useId, useMemo, useRef, useState } from 'react';
import {
  REMOTE_ONLY,
  allCountries,
  onboardingCountryName,
  searchCountries,
} from '@/constants/countries';
import { useVisitorCountry } from '@/utils/visitorCountry';

const SEARCH = '__search__';
const MAX_RESULTS = 8;

/**
 * Country choice built for a cheap phone: a native select (the phone's own
 * full-screen list) with the country the visitor is in first, then "Remote",
 * a search, and every country in alphabetical order.
 */
export function CountryPicker({
  id,
  value,
  onChange,
  invalid,
  describedBy,
  chooseLabel,
  onSearchingChange,
  startSearching = false,
  allowRemote = true,
}: {
  /** Offer "Remote (anywhere)" (a seeker's choice; a job post has a place). */
  allowRemote?: boolean;
  /** Open on the search field (while no country is chosen). */
  startSearching?: boolean;
  /** The search is open (no country picked from it yet). */
  onSearchingChange?: (open: boolean) => void;
  id: string;
  value: string;
  onChange: (code: string) => void;
  invalid?: boolean;
  describedBy?: string;
  chooseLabel: string;
}) {
  const searchId = useId();
  const visitor = useVisitorCountry();
  const [searching, setSearching] = useState(startSearching && !value);
  const notify = useRef(onSearchingChange);
  notify.current = onSearchingChange;
  useEffect(() => {
    notify.current?.(searching);
    return () => notify.current?.(false);
  }, [searching]);
  const [q, setQ] = useState('');
  const selectRef = useRef<HTMLSelectElement | null>(null);
  const countries = allCountries();
  const results = useMemo(() => {
    if (q.trim()) return searchCountries(q).slice(0, MAX_RESULTS);
    const here = countries.filter((c) => c.code === visitor);
    return [...here, ...countries.filter((c) => c.code !== visitor)].slice(0, MAX_RESULTS);
  }, [q, countries, visitor]);

  /** Close the search; the country field says what was chosen. */
  function close(code?: string) {
    if (code) onChange(code);
    setSearching(false);
    selectRef.current?.focus();
  }

  return (
    <div className="flex flex-col gap-2">
      <select
        ref={selectRef}
        id={id}
        className="input-field"
        value={searching ? SEARCH : value}
        onChange={(e) => {
          const v = e.target.value;
          setQ('');
          setSearching(v === SEARCH);
          if (v !== SEARCH) onChange(v);
        }}
        aria-invalid={invalid ? true : undefined}
        aria-describedby={describedBy}
      >
        <option value="">{chooseLabel}</option>
        {visitor && <option value={visitor}>{onboardingCountryName(visitor)}</option>}
        {allowRemote && <option value={REMOTE_ONLY}>Remote (anywhere)</option>}
        <option value={SEARCH}>Search countries…</option>
        <optgroup label="All countries">
          {countries
            .filter((c) => c.code !== visitor)
            .map((c) => (
              <option key={c.code} value={c.code}>
                {c.name}
              </option>
            ))}
        </optgroup>
      </select>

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
              if (e.key === 'Escape') close();
              if (e.key === 'Enter') {
                e.preventDefault();
                if (results[0]) close(results[0].code);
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
                  onClick={() => close(c.code)}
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
