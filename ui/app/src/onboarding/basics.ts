/**
 * The onboarding minimum, as data: the occupations offered as one-tap
 * picks (with a picture and whether the work is informal), the languages,
 * and shared copy. Adjust the lists here (not in the screens) to change
 * what is offered; simplePath.ts decides which questions each job gets.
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
  /** A picture for the tile (decorative: the label is the name). */
  icon: string;
  /**
   * informal: work found by word of mouth, by the day or in a home, never
   * asked office fields (experience band, salary band, time zones).
   */
  kind: 'informal' | 'formal';
}

export const OCCUPATIONS: Occupation[] = [
  {
    label: 'House help',
    sw: 'Msaidizi wa nyumbani',
    category: 'domestic-work',
    icon: '🏠',
    kind: 'informal',
  },
  { label: 'Nanny', sw: 'Yaya', category: 'domestic-work', icon: '👶', kind: 'informal' },
  { label: 'Cook', sw: 'Mpishi', category: 'hospitality', icon: '🍳', kind: 'informal' },
  { label: 'Waiter', sw: 'Mhudumu', category: 'hospitality', icon: '🍽️', kind: 'informal' },
  { label: 'Security guard', sw: 'Mlinzi', category: 'security', icon: '🛡️', kind: 'informal' },
  {
    label: 'Farm worker',
    sw: 'Mfanyakazi wa shamba',
    category: 'agriculture',
    icon: '🌱',
    kind: 'informal',
  },
  { label: 'Driver', sw: 'Dereva', category: 'driving', icon: '🚗', kind: 'informal' },
  {
    label: 'Motorbike rider',
    sw: 'Mwendesha bodaboda',
    category: 'driving',
    icon: '🏍️',
    kind: 'informal',
  },
  { label: 'Cleaner', sw: 'Msafishaji', category: 'cleaning', icon: '🧹', kind: 'informal' },
  {
    label: 'Construction worker',
    sw: 'Mjenzi',
    category: 'construction',
    icon: '🧱',
    kind: 'informal',
  },
  { label: 'Electrician', sw: 'Fundi umeme', category: 'trades', icon: '💡', kind: 'informal' },
  { label: 'Plumber', sw: 'Fundi bomba', category: 'trades', icon: '🚰', kind: 'informal' },
  { label: 'Mechanic', sw: 'Fundi magari', category: 'trades', icon: '🔧', kind: 'informal' },
  { label: 'Tailor', sw: 'Fundi cherehani', category: 'trades', icon: '🧵', kind: 'informal' },
  { label: 'Hairdresser', sw: 'Msusi', category: 'beauty', icon: '💇', kind: 'informal' },
  {
    label: 'Shop attendant',
    sw: 'Muuzaji dukani',
    category: 'retail',
    icon: '🛒',
    kind: 'informal',
  },
  { label: 'Sales agent', sw: 'Wakala wa mauzo', category: 'retail', icon: '🤝', kind: 'informal' },
  {
    label: 'Casual labourer',
    sw: 'Kibarua',
    category: 'casual-labour',
    icon: '💪',
    kind: 'informal',
  },
  { label: 'Teacher', sw: 'Mwalimu', category: 'education', icon: '📚', kind: 'formal' },
  { label: 'Nurse', sw: 'Muuguzi', category: 'healthcare', icon: '🩺', kind: 'formal' },
  { label: 'Accountant', sw: 'Mhasibu', category: 'finance', icon: '🧮', kind: 'formal' },
  { label: 'Receptionist', sw: 'Mpokezi', category: 'office', icon: '☎️', kind: 'formal' },
  {
    label: 'Customer service agent',
    sw: 'Huduma kwa wateja',
    category: 'office',
    icon: '🎧',
    kind: 'formal',
  },
  {
    label: 'Software developer',
    sw: 'Msanidi programu',
    category: 'technology',
    icon: '💻',
    kind: 'formal',
  },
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
 * Copy shared by the onboarding screens (the CV review). The simple path's
 * own copy is SIMPLE_COPY (simplePath.ts). English only for now.
 */
const EN = {
  'job.notType': 'Tell us the job (for example "Cook"), not the hours or contract.',
  'when.actively_looking': 'Right away',
  'when.open_to_offers': 'Within a month',
  'when.casually_browsing': 'Just looking for now',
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
