import { useId, useState } from 'react';
import type { ProfileFieldsPayload } from '@/api/profile';
import { Panel } from '@/components/dashboard/Panel';
import { LanguageSuggestions } from '@/components/onboarding/LanguagePicker';
import { SIMPLE_COPY as c } from '@/onboarding/simplePath';
import { basicsCopy } from '@/onboarding/basics';
import { workQuestionsFor, type WorkQuestion } from '@/utils/occupation';

const QUESTION: Record<WorkQuestion, { label: string; options: [string, string][] }> = {
  years: {
    label: c.yearsTitle,
    options: [
      ['lt1', c.yearsLt1],
      ['1to2', c.years1to2],
      ['3to5', c.years3to5],
      ['gt5', c.yearsGt5],
    ],
  },
  live_in: {
    label: c.liveInTitle,
    options: [
      ['yes', c.liveInYes],
      ['no', c.liveInNo],
      ['either', c.liveInEither],
    ],
  },
  driving_licence: {
    label: c.licenceTitle,
    options: [
      ['yes', c.yes],
      ['no', c.no],
    ],
  },
  own_motorbike: {
    label: c.motorbikeTitle,
    options: [
      ['yes', c.yes],
      ['no', c.no],
    ],
  },
};

const STATUS: [string, string][] = [
  ['actively_looking', basicsCopy('when.actively_looking')],
  ['open_to_offers', basicsCopy('when.open_to_offers')],
  ['casually_browsing', basicsCopy('when.casually_browsing')],
];

const field = 'mt-1 min-h-[44px] w-full rounded-md border border-muted bg-surface px-3 text-main';

/**
 * Preferences for informal work, in plain words: the job, other work you
 * can do, the questions that fit the work (years, live-in, licence,
 * motorbike), where, and when you can start. No office fields: the parent
 * offers "Show more options" for those.
 */
export function WorkPreferences({
  pf,
  onChange,
}: {
  pf: ProfileFieldsPayload;
  onChange: (patch: Partial<ProfileFieldsPayload>) => void;
}) {
  const id = useId();
  const details = pf.work_details ?? {};

  return (
    <>
      <Panel title="Your work">
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="block text-sm">
            <span className="font-medium text-main">The work you want</span>
            <input
              className={field}
              value={pf.target_job_title ?? ''}
              onChange={(e) => onChange({ target_job_title: e.target.value })}
              placeholder="For example: Cook"
            />
          </label>
          <label className="block text-sm">
            <span className="font-medium text-main">Other work you can do</span>
            <ListInput
              value={pf.preferred_roles ?? []}
              onChange={(v) => onChange({ preferred_roles: v })}
              placeholder="For example: House help, Cleaner"
            />
          </label>
          {workQuestionsFor(pf).map((q) => (
            <label key={q} className="block text-sm" htmlFor={`${id}-${q}`}>
              <span className="font-medium text-main">{QUESTION[q].label}</span>
              <select
                id={`${id}-${q}`}
                className={field}
                value={details[q] ?? ''}
                onChange={(e) => onChange({ work_details: { ...details, [q]: e.target.value } })}
                data-work-question={q}
              >
                <option value="">Not answered</option>
                {QUESTION[q].options.map(([v, l]) => (
                  <option key={v} value={v}>
                    {l}
                  </option>
                ))}
              </select>
            </label>
          ))}
        </div>
      </Panel>

      <Panel title="Where and when">
        <div className="grid gap-4 sm:grid-cols-2">
          <label className="block text-sm">
            <span className="font-medium text-main">Countries (two-letter codes)</span>
            <ListInput
              value={pf.preferred_countries ?? []}
              onChange={(v) => onChange({ preferred_countries: v })}
              placeholder="BR, DE"
              upper
            />
          </label>
          <label className="block text-sm">
            <span className="font-medium text-main">Towns or areas</span>
            <ListInput
              value={pf.preferred_locations ?? []}
              onChange={(v) => onChange({ preferred_locations: v })}
              placeholder="Your town or neighbourhood"
            />
          </label>
          <div>
            <label className="block text-sm">
              <span className="font-medium text-main">Languages you can work in</span>
              <ListInput
                value={pf.languages ?? []}
                onChange={(v) => onChange({ languages: v })}
                placeholder="English, Spanish"
              />
            </label>
            <LanguageSuggestions
              value={pf.languages ?? []}
              countries={pf.preferred_countries ?? []}
              onAdd={(l) => onChange({ languages: [...(pf.languages ?? []), l] })}
            />
          </div>
          <label className="block text-sm">
            <span className="font-medium text-main">When can you start?</span>
            <select
              className={field}
              value={pf.job_search_status ?? ''}
              onChange={(e) => onChange({ job_search_status: e.target.value })}
            >
              <option value="">Not answered</option>
              {STATUS.map(([v, l]) => (
                <option key={v} value={v}>
                  {l}
                </option>
              ))}
            </select>
          </label>
        </div>
      </Panel>
    </>
  );
}

function splitList(v: string, upper: boolean): string[] {
  return v
    .split(/[,;]/)
    .map((x) => (upper ? x.trim().toUpperCase() : x.trim()))
    .filter(Boolean);
}

/**
 * A comma-separated list the seeker can type freely: the text is kept as
 * typed (commas and spaces included) and the parsed list is reported on
 * every change.
 */
function ListInput({
  value,
  onChange,
  placeholder,
  upper = false,
}: {
  value: readonly string[];
  onChange: (v: string[]) => void;
  placeholder?: string;
  upper?: boolean;
}) {
  const [raw, setRaw] = useState(() => value.join(', '));
  return (
    <input
      className={field}
      value={raw}
      onChange={(e) => {
        setRaw(e.target.value);
        onChange(splitList(e.target.value, upper));
      }}
      onBlur={() => setRaw(splitList(raw, upper).join(', '))}
      placeholder={placeholder}
    />
  );
}
