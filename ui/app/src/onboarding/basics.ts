/**
 * The onboarding minimum, as data: the occupations offered as one-tap
 * picks, the languages, and the copy of the three short screens. Adjust the
 * lists here (not in the form) to change what is asked.
 *
 * Contract with matching (CV-less seekers):
 *  - target_job_title is what the match vector is built from without a CV;
 *    with picks and no typed job, it is the first pick.
 *  - every pick is sent in job_types and stored as a preferred role (an extra
 *    seeker title), so labels are concrete occupations in plain English,
 *    never category slugs or employment types ("full-time"). `category` maps
 *    a pick to the listing category (definitions/opportunity-kinds/job.yaml)
 *    for later filtering; it is never sent as a role.
 *  - country (ISO-2) is required; town, phone and WhatsApp are optional.
 *  - languages default from the country (KE/TZ/UG: English + Kiswahili), so
 *    Swahili postings are not filtered out.
 */

export interface Occupation {
  /** Stored value and English label. */
  label: string;
  /** Kiswahili name, shown under the label. */
  sw: string;
  category: string;
}

export const OCCUPATIONS: Occupation[] = [
  { label: 'House help', sw: 'Msaidizi wa nyumbani', category: 'domestic-work' },
  { label: 'Nanny', sw: 'Yaya', category: 'domestic-work' },
  { label: 'Cook', sw: 'Mpishi', category: 'hospitality' },
  { label: 'Waiter', sw: 'Mhudumu', category: 'hospitality' },
  { label: 'Security guard', sw: 'Mlinzi', category: 'security' },
  { label: 'Farm worker', sw: 'Mfanyakazi wa shamba', category: 'agriculture' },
  { label: 'Driver', sw: 'Dereva', category: 'driving' },
  { label: 'Motorbike rider', sw: 'Mwendesha bodaboda', category: 'driving' },
  { label: 'Cleaner', sw: 'Msafishaji', category: 'cleaning' },
  { label: 'Construction worker', sw: 'Mjenzi', category: 'construction' },
  { label: 'Electrician', sw: 'Fundi umeme', category: 'trades' },
  { label: 'Plumber', sw: 'Fundi bomba', category: 'trades' },
  { label: 'Mechanic', sw: 'Fundi magari', category: 'trades' },
  { label: 'Tailor', sw: 'Fundi cherehani', category: 'trades' },
  { label: 'Hairdresser', sw: 'Msusi', category: 'beauty' },
  { label: 'Barber', sw: 'Kinyozi', category: 'beauty' },
  { label: 'Shop attendant', sw: 'Muuzaji dukani', category: 'retail' },
  { label: 'Sales agent', sw: 'Wakala wa mauzo', category: 'retail' },
  { label: 'Casual labourer', sw: 'Kibarua', category: 'casual-labour' },
  { label: 'Teacher', sw: 'Mwalimu', category: 'education' },
  { label: 'Nurse', sw: 'Muuguzi', category: 'healthcare' },
  { label: 'Accountant', sw: 'Mhasibu', category: 'finance' },
  { label: 'Receptionist', sw: 'Mpokezi', category: 'office' },
  { label: 'Customer service agent', sw: 'Huduma kwa wateja', category: 'office' },
  { label: 'Software developer', sw: 'Msanidi programu', category: 'technology' },
];

/** At most this many picks: enough for "cook or house help", not a wish list. */
export const MAX_OCCUPATIONS = 3;

export const LANGUAGES: { code: string; label: string }[] = [
  { code: 'en', label: 'English' },
  { code: 'sw', label: 'Kiswahili' },
  { code: 'fr', label: 'French' },
  { code: 'ar', label: 'Arabic' },
  { code: 'am', label: 'Amharic' },
];

const SWAHILI_COUNTRIES = new Set(['KE', 'TZ', 'UG']);

/** Employment types: how someone wants to work, not the job (pkg/domain IsEmploymentType). */
const EMPLOYMENT_TYPES = new Set([
  'full-time',
  'full time',
  'fulltime',
  'part-time',
  'part time',
  'parttime',
  'contract',
  'freelance',
  'temporary',
  'casual',
  'internship',
  'remote',
  'hybrid',
  'onsite',
  'on-site',
]);

export function isEmploymentType(s: string): boolean {
  return EMPLOYMENT_TYPES.has(s.trim().toLowerCase());
}

/** Languages a seeker in `country` most likely works in. */
export function defaultLanguages(country: string): string[] {
  return SWAHILI_COUNTRIES.has(country.toUpperCase()) ? ['en', 'sw'] : ['en'];
}

export type Availability = 'actively_looking' | 'open_to_offers' | 'casually_browsing';

export const AVAILABILITY: Availability[] = [
  'actively_looking',
  'open_to_offers',
  'casually_browsing',
];

/**
 * Screen copy. English ships; a Kiswahili catalog drops in as `sw` with the
 * same keys (missing keys fall back to English).
 */
const EN = {
  'step.job': 'The work you want',
  'step.place': 'Where',
  'step.when': 'When you can start',
  'job.title': 'What work are you looking for?',
  'job.lead': 'Tap up to 3. No CV needed.',
  'job.other': 'Another job',
  'job.otherHint': 'For example: welder, chef, data clerk',
  'job.error': 'Pick a job or type the one you want.',
  'job.max': 'You can pick up to 3. Tap one to remove it.',
  'job.notType': 'Tell us the job (for example "Cook"), not the hours or contract.',
  'cv.shortcut': 'Have a CV? Upload it instead.',
  'cv.title': 'Have a CV?',
  'cv.lead': 'Upload it and we fill in what we can. You can skip this.',
  'place.title': 'Where do you want to work?',
  'place.country': 'Country',
  'place.countryChoose': 'Choose a country',
  'place.countryError': 'Choose the country you want to work in.',
  'place.searchPick': 'Pick your country from the search results to go on.',
  'place.town': 'Town or area',
  'place.townHint': 'For example: Kisumu, Westlands',
  'place.languages': 'Languages you can work in',
  'when.title': 'When can you start?',
  'when.actively_looking': 'Right away',
  'when.open_to_offers': 'Within a month',
  'when.casually_browsing': 'Just looking for now',
  'when.phone': 'Phone number',
  'when.phoneHint': 'So employers and we can reach you. Not shown publicly.',
  'when.phoneError': 'That does not look like a phone number. Check it or leave it empty.',
  'when.whatsapp': 'Send me new jobs on WhatsApp',
  optional: 'optional',
  next: 'Next',
  back: 'Back',
  finish: 'See my matches',
  saving: 'Finding your matches…',
  preferChat: 'Prefer to answer in a chat?',
} as const;

export type BasicsCopyKey = keyof typeof EN;

const CATALOG: Record<string, Partial<Record<BasicsCopyKey, string>>> = { en: EN };

export function basicsCopy(key: BasicsCopyKey, lang = 'en'): string {
  return CATALOG[lang]?.[key] ?? EN[key];
}

/** Loose phone check: digits with optional +, spaces, dashes; 7–15 digits. */
export function looksLikePhone(raw: string): boolean {
  const v = raw.trim();
  if (!/^\+?[\d\s\-().]+$/.test(v)) return false;
  const digits = v.replace(/\D/g, '');
  return digits.length >= 7 && digits.length <= 15;
}
