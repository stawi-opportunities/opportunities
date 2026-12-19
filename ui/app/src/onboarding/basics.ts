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
 *  - languages default from the country (English plus the language most people
 *    there speak: Portuguese in Brazil, Kiswahili in Kenya), so postings in
 *    that language are not filtered out.
 */

export interface Occupation {
  /** Stored value and English label. */
  label: string;
  /** Kiswahili name, shown under the label where Kiswahili is spoken. */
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

/** Languages offered, most spoken first. */
export const LANGUAGES: { code: string; label: string }[] = [
  { code: 'en', label: 'English' },
  { code: 'es', label: 'Spanish' },
  { code: 'fr', label: 'French' },
  { code: 'ar', label: 'Arabic' },
  { code: 'pt', label: 'Portuguese' },
  { code: 'de', label: 'German' },
  { code: 'hi', label: 'Hindi' },
  { code: 'zh', label: 'Chinese' },
  { code: 'bn', label: 'Bengali' },
  { code: 'ru', label: 'Russian' },
  { code: 'ur', label: 'Urdu' },
  { code: 'id', label: 'Indonesian' },
  { code: 'ja', label: 'Japanese' },
  { code: 'sw', label: 'Kiswahili' },
  { code: 'tr', label: 'Turkish' },
  { code: 'vi', label: 'Vietnamese' },
  { code: 'ko', label: 'Korean' },
  { code: 'it', label: 'Italian' },
  { code: 'pl', label: 'Polish' },
  { code: 'uk', label: 'Ukrainian' },
  { code: 'nl', label: 'Dutch' },
  { code: 'ro', label: 'Romanian' },
  { code: 'th', label: 'Thai' },
  { code: 'ms', label: 'Malay' },
  { code: 'am', label: 'Amharic' },
  { code: 'ne', label: 'Nepali' },
  { code: 'el', label: 'Greek' },
  { code: 'cs', label: 'Czech' },
  { code: 'hu', label: 'Hungarian' },
  { code: 'sv', label: 'Swedish' },
  { code: 'no', label: 'Norwegian' },
  { code: 'da', label: 'Danish' },
  { code: 'fi', label: 'Finnish' },
];

const LANGUAGE_CODES = new Set(LANGUAGES.map((l) => l.code));
const LANGUAGE_WORDS: [string, string][] = [
  ...LANGUAGES.map((l): [string, string] => [l.label.toLowerCase(), l.code]),
  ['swahili', 'sw'],
  ['mandarin', 'zh'],
];

/** Offered language codes for names or tags ("Swahili (native)", "pt"). */
export function languageCodes(raw: readonly string[] | undefined): string[] {
  const out: string[] = [];
  for (const l of raw ?? []) {
    const low = l.trim().toLowerCase();
    const code = low.length === 2 ? low : LANGUAGE_WORDS.find(([word]) => low.includes(word))?.[1];
    if (code && LANGUAGE_CODES.has(code) && !out.includes(code)) out.push(code);
  }
  return out;
}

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

/** Where the language of work is not the one the browser's data gives. */
// prettier-ignore
const WORK_LANGUAGE: Record<string, string> = {
  UG: 'sw', NO: 'no',
  SN: 'fr', ML: 'fr', BF: 'fr', NE: 'fr', TG: 'fr', BJ: 'fr', CF: 'fr', TD: 'fr', GN: 'fr', MG: 'fr',
  CG: 'fr', GA: 'fr', CD: 'fr', BI: 'fr', RW: 'fr', HT: 'fr',
  MZ: 'pt', AO: 'pt', GW: 'pt', ST: 'pt', CV: 'pt', TL: 'pt', PY: 'es',
};

/**
 * The language most people in a country work in beside English, mostly from the browser's own data
 * ("DE" → "de"); '' when it is English, not one we offer, or unknown.
 */
export function homeLanguage(country: string): string {
  if (!/^[A-Za-z]{2}$/.test(country)) return '';
  const known = WORK_LANGUAGE[country.toUpperCase()];
  if (known) return known;
  try {
    const { language } = new Intl.Locale(`und-${country}`).maximize();
    return language !== 'en' && LANGUAGE_CODES.has(language) ? language : '';
  } catch {
    return '';
  }
}

/** Countries where many work in more languages than homeLanguage gives. */
// prettier-ignore
const ALSO_SPOKEN: Record<string, string[]> = {
  UG: ['sw'], RW: ['fr', 'sw'], BI: ['fr', 'sw'], CD: ['fr', 'sw'], CM: ['fr'], DJ: ['fr', 'ar'], MU: ['fr'],
  MA: ['ar', 'fr'], DZ: ['ar', 'fr'], TN: ['ar', 'fr'], LB: ['ar', 'fr'],
  AE: ['ar', 'hi', 'ur'], SA: ['ar', 'ur', 'hi'], QA: ['ar', 'hi', 'ur'], KW: ['ar', 'hi', 'ur'],
  BH: ['ar', 'hi', 'ur'], OM: ['ar', 'hi', 'ur'],
  IN: ['hi', 'bn', 'ur'], SG: ['zh', 'ms'], MY: ['ms', 'zh'], HK: ['zh'],
  CH: ['de', 'fr', 'it'], BE: ['nl', 'fr', 'de'], LU: ['fr', 'de'], CA: ['fr'], US: ['es'], KZ: ['ru'],
};

/** Languages to offer someone in `country` as one tap, beside English. */
export function spokenLanguages(country: string): string[] {
  const also = ALSO_SPOKEN[country.toUpperCase()];
  if (also) return also;
  const home = homeLanguage(country);
  return home ? [home] : [];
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
  if (!/^\(?\+?[\d\s\-().]+$/.test(v)) return false;
  const digits = v.replace(/\D/g, '');
  return digits.length >= 7 && digits.length <= 15;
}
