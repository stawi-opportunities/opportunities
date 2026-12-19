/**
 * The simple onboarding path, for a seeker without a CV: one plain question
 * per screen, big tappable answers, and only the questions that fit the
 * work (years doing it for everyone; live-in for a house help or nanny; a
 * licence for a driver or rider; a motorbike for a rider). It never asks
 * the office fields (experience band, salary, time zones, work permits).
 *
 * The answers meet the server's onboarding minimum (a job, and a country or
 * Remote) and go to POST /candidates/onboard; the occupation answers travel
 * as work_details (pkg/domain/work_details.go holds the allowed values).
 */
import type { OnboardingChatFields } from '@/api/candidates';
import type { OnboardingPayload } from '@/api/profile';
import { REMOTE_ONLY, isPickableCountry } from '@/constants/countries';
import { MAX_OCCUPATIONS, OCCUPATIONS, isEmploymentType, languageCodes } from './basics';

export type SimpleStep =
  | 'job'
  | 'years'
  | 'live_in'
  | 'licence'
  | 'motorbike'
  | 'country'
  | 'town'
  | 'languages'
  | 'phone';

export type YearsAnswer = '' | 'lt1' | '1to2' | '3to5' | 'gt5';
export type YesNo = '' | 'yes' | 'no';
export type LiveInAnswer = '' | 'yes' | 'no' | 'either';

export interface SimpleAnswers {
  occupations: string[];
  /** Set only when the seeker chose "Other job" and typed it. */
  otherJob: string;
  years: YearsAnswer;
  liveIn: LiveInAnswer;
  licence: YesNo;
  motorbike: YesNo;
  /** ISO-2, or REMOTE_ONLY. */
  country: string;
  town: string;
  /** Languages the seeker chose (languageCodes); none when they skipped the question. */
  languages: string[];
  phone: string;
  /** The country the phone number is from (ISO-2), '' when not chosen. */
  phoneCountry: string;
  whatsapp: boolean;
}

export const EMPTY_SIMPLE_ANSWERS: SimpleAnswers = {
  occupations: [],
  otherJob: '',
  years: '',
  liveIn: '',
  licence: '',
  motorbike: '',
  country: '',
  town: '',
  languages: [],
  phone: '',
  phoneCountry: '',
  whatsapp: false,
};

const LIVE_IN_JOBS = new Set(['House help', 'Nanny']);
const LICENCE_JOBS = new Set(['Driver', 'Motorbike rider']);
const MOTORBIKE_JOBS = new Set(['Motorbike rider']);
/** Jobs that can be done from anywhere: only these are offered "Remote". */
const REMOTE_JOBS = new Set([
  'Software developer',
  'Customer service agent',
  'Accountant',
  'Teacher',
  'Sales agent',
]);

/** The screens this seeker sees, in order. */
export function simpleSteps(a: Pick<SimpleAnswers, 'occupations' | 'otherJob'>): SimpleStep[] {
  const picks = a.occupations;
  const steps: SimpleStep[] = ['job', 'years'];
  if (picks.some((p) => LIVE_IN_JOBS.has(p))) steps.push('live_in');
  if (picks.some((p) => LICENCE_JOBS.has(p))) steps.push('licence');
  if (picks.some((p) => MOTORBIKE_JOBS.has(p))) steps.push('motorbike');
  steps.push('country', 'town', 'languages', 'phone');
  return steps;
}

/** Offer "Remote (anywhere)" only for work that can be done remotely. */
export function allowsRemote(occupations: readonly string[]): boolean {
  return occupations.some((o) => REMOTE_JOBS.has(o));
}

/** Answers to send in work_details: only those whose question was asked. */
function workDetails(a: SimpleAnswers): Record<string, string> {
  const asked = new Set(simpleSteps(a));
  const out: Record<string, string> = {};
  if (a.years) out.years = a.years;
  if (asked.has('live_in') && a.liveIn) out.live_in = a.liveIn;
  if (asked.has('licence') && a.licence) out.driving_licence = a.licence;
  if (asked.has('motorbike') && a.motorbike) out.own_motorbike = a.motorbike;
  return out;
}

/** The onboard request for these answers. */
export function simpleAnswersToPayload(a: SimpleAnswers): OnboardingPayload {
  const other = a.otherJob.trim();
  const remote = a.country === REMOTE_ONLY;
  const country = remote ? '' : a.country;
  const phone = a.phone.trim();
  return {
    target_job_title: other || a.occupations[0] || '',
    job_types: a.occupations,
    experience_level: '',
    job_search_status: 'actively_looking',
    wants_ats_report: false,
    preferred_regions: remote ? ['remote'] : [],
    preferred_timezones: [],
    preferred_languages: a.languages,
    country,
    town: a.town.trim() || undefined,
    phone: phone || undefined,
    phone_country: (phone && a.phoneCountry) || undefined,
    whatsapp_alerts: a.whatsapp || undefined,
    work_details: workDetails(a),
    plan: 'starter',
    agree_terms: true,
  };
}

/** True when this occupation label is one of the tiles. */
export function isKnownOccupation(label: string): boolean {
  return OCCUPATIONS.some((o) => o.label === label);
}

/** Screen copy: short, plain words. English only for now. */
export const SIMPLE_COPY = {
  jobTitle: 'What work do you do?',
  jobLead: 'Tap up to 3.',
  jobOther: 'Other job',
  jobOtherLabel: 'Type the work you do',
  jobOtherHint: 'For example: welder, chef, data clerk',
  jobError: 'Tap the work you do, or choose Other job and type it.',
  jobMax: 'You can pick up to 3. Tap one to remove it.',
  jobNotType: 'Tell us the work (for example "Cook"), not the hours.',
  yearsTitle: 'How long have you done this work?',
  yearsLt1: 'Less than 1 year',
  years1to2: '1 to 2 years',
  years3to5: '3 to 5 years',
  yearsGt5: 'More than 5 years',
  liveInTitle: 'Can you live at the home where you work?',
  liveInYes: 'Yes, I can live in',
  liveInNo: 'No, I go home every day',
  liveInEither: 'Either is fine',
  licenceTitle: 'Do you have a driving licence?',
  motorbikeTitle: 'Do you have your own motorbike?',
  yes: 'Yes',
  no: 'No',
  countryTitle: 'Which country do you want to work in?',
  countryOther: 'Another country',
  countryLabel: 'Country',
  countryChoose: 'Choose a country',
  countryRemote: 'From home (remote)',
  countryError: 'Choose the country you want to work in.',
  townTitle: 'Which town or area?',
  townLead: 'Jobs near you show first.',
  townLabel: 'Town or area',
  townHint: 'Your town or neighbourhood',
  languagesTitle: 'Which languages can you work in?',
  languagesLead: 'Tap every one you speak. Some jobs ask for one.',
  phoneTitle: 'Can we reach you on your phone?',
  phoneLead: 'Employers and we use it to call you. It is not shown to the public.',
  phoneLabel: 'Phone number',
  phoneCountryLabel: 'Country of this number',
  phoneCountryError: 'Choose the country this number is from.',
  phoneError: 'That does not look like a phone number. Check it or leave it empty.',
  phoneErrorIn: (country: string) =>
    `That does not look like a phone number from ${country}. Check it, or the country above.`,
  phoneNotChecked:
    'We could not check this number. Type it with + and its country code, for example +44 7400 123456, or try again.',
  phoneCheck: 'Check the full number above. If it is right, tap Finish again.',
  phoneConfirm: (country: string) => `Is this number from ${country}?`,
  phoneConfirmYes: 'Yes, it is',
  phoneConfirmNo: 'No, choose its country',
  phoneFull: (phone: string, country: string) =>
    `We will use ${phone}${country ? ` (${country})` : ''}`,
  whatsapp: 'Send me new jobs on WhatsApp',
  next: 'Next',
  back: 'Back',
  skip: 'Skip',
  finish: 'Finish',
  saving: 'Saving…',
} as const;

/** Resume answers from a saved draft or profile (the job, place and town). */
export function simpleAnswersFromFields(f: OnboardingChatFields): SimpleAnswers {
  const title = f.target_job_title?.trim() ?? '';
  const picks = [title, ...(f.job_types ?? [])]
    .map((j) => OCCUPATIONS.find((o) => o.label.toLowerCase() === j.trim().toLowerCase())?.label)
    .filter((l, i, all): l is string => Boolean(l) && all.indexOf(l) === i)
    .slice(0, MAX_OCCUPATIONS);
  const titleKnown = picks.some((p) => p.toLowerCase() === title.toLowerCase());
  const cc = (f.preferred_countries?.[0] ?? f.country ?? '').toUpperCase();
  const country = isPickableCountry(cc)
    ? cc
    : f.preferred_regions?.includes('remote')
      ? REMOTE_ONLY
      : '';
  return {
    ...EMPTY_SIMPLE_ANSWERS,
    occupations: picks,
    otherJob: title && !titleKnown && !isEmploymentType(title) ? title : '',
    country,
    town: f.town?.trim() ?? '',
    languages: languageCodes(f.preferred_languages),
  };
}

/** Draft fields for these answers (the onboarding autosave). */
export function simpleAnswersToFields(
  a: SimpleAnswers,
  base: OnboardingChatFields
): OnboardingChatFields {
  const p = simpleAnswersToPayload(a);
  return {
    ...base,
    target_job_title: p.target_job_title || base.target_job_title,
    job_types: p.job_types,
    country: p.country,
    preferred_countries: p.country ? [p.country] : [],
    preferred_regions: p.preferred_regions.length ? p.preferred_regions : base.preferred_regions,
    town: p.town,
    preferred_languages: p.preferred_languages,
    job_search_status: p.job_search_status,
  };
}
