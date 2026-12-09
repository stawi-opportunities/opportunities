import type { OnboardingChatFields } from '@/api/candidates';
import type { ProfileFieldsPayload } from '@/api/profile';
import { LANGUAGES } from './basics';

const LANGUAGE_NAMES: Record<string, string> = {
  english: 'en',
  swahili: 'sw',
  kiswahili: 'sw',
  french: 'fr',
  arabic: 'ar',
  amharic: 'am',
};

function languageCodes(langs: string[]): string[] {
  const out: string[] = [];
  for (const l of langs) {
    const low = l.trim().toLowerCase();
    const code =
      low.length === 2 ? low : Object.entries(LANGUAGE_NAMES).find(([n]) => low.includes(n))?.[1];
    if (code && LANGUAGES.some((x) => x.code === code) && !out.includes(code)) out.push(code);
  }
  return out;
}

/**
 * Fill the answers the draft lacks from the saved profile (CV reading,
 * profile hub, an earlier onboarding), so a seeker sent back for one
 * missing answer sees what we already know instead of a blank form.
 */
export function withProfileDefaults(
  f: OnboardingChatFields,
  pf: ProfileFieldsPayload | null | undefined
): OnboardingChatFields {
  if (!pf) return f;
  const out = { ...f };
  if (!out.target_job_title?.trim() && pf.target_job_title?.trim()) {
    out.target_job_title = pf.target_job_title.trim();
  }
  if (!out.job_types?.length && pf.preferred_roles?.length) out.job_types = pf.preferred_roles;
  if (!out.preferred_countries?.length && pf.preferred_countries?.length) {
    out.preferred_countries = pf.preferred_countries.map((c) => c.toUpperCase());
  }
  if (!out.preferred_regions?.length && pf.preferred_regions?.length) {
    out.preferred_regions = pf.preferred_regions;
  }
  if (!out.preferred_languages?.length && pf.languages?.length) {
    const codes = languageCodes(pf.languages);
    if (codes.length) out.preferred_languages = codes;
  }
  if (!out.town?.trim() && pf.preferred_locations?.[0]?.trim()) {
    out.town = pf.preferred_locations[0].trim();
  }
  if (!out.job_search_status && pf.job_search_status) out.job_search_status = pf.job_search_status;
  if (!out.experience_level && pf.experience_level) out.experience_level = pf.experience_level;
  return out;
}
