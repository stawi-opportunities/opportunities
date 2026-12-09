/**
 * Whether a seeker's work is informal (house help, cook, rider…), from
 * their profile: the screens then ask what fits the work (years doing it,
 * live-in, a licence, a motorbike) instead of office fields, and a CV is
 * optional (the "My work" photos are the alternative).
 */
import type { ProfileFieldsPayload } from '@/api/profile';
import { OCCUPATIONS } from '@/onboarding/basics';
import { simpleSteps } from '@/onboarding/simplePath';

export type WorkQuestion = 'years' | 'live_in' | 'driving_licence' | 'own_motorbike';

type Seeker = Pick<ProfileFieldsPayload, 'target_job_title' | 'preferred_roles'> & {
  work_details?: Record<string, string>;
};

function occupationsOf(pf: Seeker) {
  const titles = [pf.target_job_title ?? '', ...(pf.preferred_roles ?? [])].map((t) =>
    t.trim().toLowerCase()
  );
  return OCCUPATIONS.filter((o) => titles.includes(o.label.toLowerCase()));
}

/** True when the seeker's work is informal (see OCCUPATIONS kind). */
export function isInformalSeeker(pf: Seeker): boolean {
  const title = pf.target_job_title?.trim().toLowerCase() ?? '';
  const main = OCCUPATIONS.find((o) => o.label.toLowerCase() === title);
  if (main) return main.kind === 'informal';
  if (occupationsOf(pf).some((o) => o.kind === 'informal')) return true;
  // A typed job answered on the simple path.
  return Object.keys(pf.work_details ?? {}).length > 0;
}

/** The occupation questions that fit this seeker's work. */
export function workQuestionsFor(pf: Seeker): WorkQuestion[] {
  const steps = simpleSteps({ occupations: occupationsOf(pf).map((o) => o.label), otherJob: '' });
  const out: WorkQuestion[] = ['years'];
  if (steps.includes('live_in')) out.push('live_in');
  if (steps.includes('licence')) out.push('driving_licence');
  if (steps.includes('motorbike')) out.push('own_motorbike');
  return out;
}
