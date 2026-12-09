/**
 * The "I have a CV" onboarding: what the CV reading found (the profile
 * fields the server merged from it) as editable answers, what is still
 * missing for the server's onboarding minimum (a job, and a country or
 * Remote), and the onboard request for the confirmed answers.
 */
import type { OnboardingPayload, ProfileFieldsPayload } from '@/api/profile';
import { EXPERIENCE_LEVELS, REMOTE_ONLY, isPickableCountry } from '@/constants/countries';
import { AVAILABILITY, LANGUAGES, defaultLanguages, type Availability } from './basics';

export interface CvReview {
  job: string;
  /** Other job titles from the CV, sent as extra roles. */
  roles: string[];
  /** An EXPERIENCE_LEVELS value, or '' (not sure). */
  experience: string;
  /** Years of experience the CV shows (display only). */
  years: number;
  /** ISO-2, REMOTE_ONLY or ''. */
  country: string;
  town: string;
  languages: string[];
  availability: Availability;
  /** Display only: edited later in CV and preferences. */
  skills: string[];
  education: string;
  contacts: number;
}

const MAX_SKILLS = 10;
const MAX_ROLES = 5;
const LEVELS = new Set(EXPERIENCE_LEVELS.map((x) => x.value));
const LANGUAGE_WORDS: Record<string, string> = {
  english: 'en',
  swahili: 'sw',
  kiswahili: 'sw',
  french: 'fr',
  arabic: 'ar',
  amharic: 'am',
};

function languageCodes(raw: readonly string[] | undefined): string[] {
  const out: string[] = [];
  for (const l of raw ?? []) {
    const low = l.trim().toLowerCase();
    const code =
      low.length === 2
        ? low
        : Object.entries(LANGUAGE_WORDS).find(([word]) => low.includes(word))?.[1];
    if (code && LANGUAGES.some((x) => x.code === code) && !out.includes(code)) out.push(code);
  }
  return out;
}

function uniq(list: readonly (string | undefined)[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of list) {
    const v = raw?.trim();
    if (!v || seen.has(v.toLowerCase())) continue;
    seen.add(v.toLowerCase());
    out.push(v);
  }
  return out;
}

function educationLine(pf: ProfileFieldsPayload): string {
  const row = pf.education_history?.[0];
  if (row) {
    const parts = uniq(
      ['degree', 'field', 'school'].map((k) => {
        const v = row[k];
        return typeof v === 'string' ? v : undefined;
      })
    );
    if (parts.length) return parts.join(', ');
  }
  return pf.education?.trim() ?? '';
}

/** Editable answers from what the CV reading found (null: nothing yet). */
export function cvReviewFrom(pf: ProfileFieldsPayload | null | undefined): CvReview {
  const f = pf ?? {};
  const job = (f.target_job_title || f.current_title || '').trim();
  const level = [f.experience_level, f.seniority].find((v) => v && LEVELS.has(v)) ?? '';
  const cc = (f.preferred_countries?.[0] ?? '').toUpperCase();
  const country = isPickableCountry(cc)
    ? cc
    : f.preferred_regions?.includes('remote')
      ? REMOTE_ONLY
      : '';
  const langs = languageCodes(f.languages);
  const status = f.job_search_status as Availability | undefined;
  return {
    job,
    roles: uniq(f.preferred_roles ?? [])
      .filter((r) => r.toLowerCase() !== job.toLowerCase())
      .slice(0, MAX_ROLES),
    experience: level,
    years: f.years_experience ?? 0,
    country,
    town: f.preferred_locations?.[0]?.trim() ?? '',
    languages: langs.length ? langs : defaultLanguages(country),
    availability: status && AVAILABILITY.includes(status) ? status : 'actively_looking',
    skills: uniq([...(f.strong_skills ?? []), ...(f.skills ?? [])]).slice(0, MAX_SKILLS),
    education: educationLine(f),
    contacts: f.cv_contact_ids?.length ?? 0,
  };
}

/** The required answers the CV did not give. */
export function cvReviewMissing(r: CvReview): ('job' | 'country')[] {
  const out: ('job' | 'country')[] = [];
  if (!r.job.trim()) out.push('job');
  if (!r.country) out.push('country');
  return out;
}

/** The onboard request for the confirmed answers. */
export function cvAnswersToPayload(r: CvReview): OnboardingPayload {
  const remote = r.country === REMOTE_ONLY;
  return {
    target_job_title: r.job.trim(),
    job_types: r.roles,
    experience_level: r.experience,
    job_search_status: r.availability,
    wants_ats_report: false,
    preferred_regions: remote ? ['remote'] : [],
    preferred_timezones: [],
    preferred_languages: r.languages,
    country: remote ? '' : r.country,
    town: r.town.trim() || undefined,
    plan: 'starter',
    agree_terms: true,
  };
}
