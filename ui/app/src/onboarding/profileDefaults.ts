import type { OnboardingChatFields } from '@/api/candidates';
import type { ProfileFieldsPayload } from '@/api/profile';
import { languageCodes } from './basics';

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
