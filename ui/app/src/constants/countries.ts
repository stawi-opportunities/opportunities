// Relative imports only: the Pages Functions import this file (listingState).
import { countryName } from '../utils/countryName';

/** Onboarding's "Remote (anywhere)" choice: no country, preferred_regions ["remote"]. */
export const REMOTE_ONLY = 'REMOTE';

/** East Africa first: where most seekers are. */
export const EAST_AFRICA: { code: string; name: string }[] = [
  { code: 'KE', name: 'Kenya' },
  { code: 'UG', name: 'Uganda' },
  { code: 'TZ', name: 'Tanzania' },
  { code: 'RW', name: 'Rwanda' },
  { code: 'ET', name: 'Ethiopia' },
  { code: 'BI', name: 'Burundi' },
  { code: 'SS', name: 'South Sudan' },
  { code: 'SO', name: 'Somalia' },
  { code: 'CD', name: 'DR Congo' },
  { code: 'DJ', name: 'Djibouti' },
  { code: 'ER', name: 'Eritrea' },
];

/**
 * The rest of Africa, alphabetical, territories included. With EAST_AFRICA it
 * is the API's list (market.AfricaCountries); ui/e2e/unit/african-countries
 * keeps the two equal.
 */
export const REST_OF_AFRICA: { code: string; name: string }[] = [
  { code: 'DZ', name: 'Algeria' },
  { code: 'AO', name: 'Angola' },
  { code: 'BJ', name: 'Benin' },
  { code: 'BW', name: 'Botswana' },
  { code: 'BF', name: 'Burkina Faso' },
  { code: 'CV', name: 'Cabo Verde' },
  { code: 'CM', name: 'Cameroon' },
  { code: 'CF', name: 'Central African Republic' },
  { code: 'TD', name: 'Chad' },
  { code: 'KM', name: 'Comoros' },
  { code: 'CG', name: 'Congo (Brazzaville)' },
  { code: 'CI', name: "Côte d'Ivoire" },
  { code: 'EG', name: 'Egypt' },
  { code: 'GQ', name: 'Equatorial Guinea' },
  { code: 'SZ', name: 'Eswatini' },
  { code: 'GA', name: 'Gabon' },
  { code: 'GM', name: 'Gambia' },
  { code: 'GH', name: 'Ghana' },
  { code: 'GN', name: 'Guinea' },
  { code: 'GW', name: 'Guinea-Bissau' },
  { code: 'LS', name: 'Lesotho' },
  { code: 'LR', name: 'Liberia' },
  { code: 'LY', name: 'Libya' },
  { code: 'MG', name: 'Madagascar' },
  { code: 'MW', name: 'Malawi' },
  { code: 'ML', name: 'Mali' },
  { code: 'MR', name: 'Mauritania' },
  { code: 'MU', name: 'Mauritius' },
  { code: 'YT', name: 'Mayotte' },
  { code: 'MA', name: 'Morocco' },
  { code: 'MZ', name: 'Mozambique' },
  { code: 'NA', name: 'Namibia' },
  { code: 'NE', name: 'Niger' },
  { code: 'NG', name: 'Nigeria' },
  { code: 'RE', name: 'Réunion' },
  { code: 'SH', name: 'Saint Helena' },
  { code: 'ST', name: 'São Tomé and Príncipe' },
  { code: 'SN', name: 'Senegal' },
  { code: 'SC', name: 'Seychelles' },
  { code: 'SL', name: 'Sierra Leone' },
  { code: 'ZA', name: 'South Africa' },
  { code: 'SD', name: 'Sudan' },
  { code: 'TG', name: 'Togo' },
  { code: 'TN', name: 'Tunisia' },
  { code: 'EH', name: 'Western Sahara' },
  { code: 'ZM', name: 'Zambia' },
  { code: 'ZW', name: 'Zimbabwe' },
];

/** Every African country and territory code. */
export const AFRICAN_COUNTRY_CODES: readonly string[] = [...EAST_AFRICA, ...REST_OF_AFRICA].map(
  (c) => c.code
);

const AFRICAN = new Set(AFRICAN_COUNTRY_CODES);

/** True for an African ISO-2 code (upper case). */
export function isAfricanCountry(code: string): boolean {
  return AFRICAN.has(code);
}

/** True for the ISO-2 code of an African country. */
export function isAfricanCountry(code: string): boolean {
  return AFRICAN.has(code.toUpperCase());
}

/** Every ISO 3166-1 alpha-2 country outside Africa (names from the browser). */
const OTHER_CODES = (
  'AD AE AF AG AI AL AM AQ AR AS AT AU AW AX AZ BA BB BD BE BG BH BL BM BN BO BQ BR BS BT BV ' +
  'BY BZ CA CC CH CK CL CN CO CR CU CW CX CY CZ DE DK DM DO EC EE ES FI FJ FK FM FO FR GB GD ' +
  'GE GF GG GI GL GP GR GS GT GU GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO ' +
  'JP KG KH KI KN KP KR KW KY KZ LA LB LC LI LK LT LU LV MC MD ME MF MH MK MM MN MO MP MQ MS ' +
  'MT MV MX MY NC NF NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE ' +
  'RO RS RU SA SB SE SG SH SI SJ SK SM SR SV SX SY TC TF TH TJ TK TL TM TO TR TT TV TW UA UM ' +
  'US UY UZ VA VC VE VG VI VN VU WF WS XK YE YT'
)
  .split(' ')
  .filter((c) => c && !AFRICAN.has(c));

let others: { code: string; name: string }[] | null = null;

/** Every other country, alphabetical by English name. */
export function otherCountries(): { code: string; name: string }[] {
  others ??= OTHER_CODES.map((code) => ({ code, name: countryName(code) })).sort((a, b) =>
    a.name.localeCompare(b.name)
  );
  return others;
}

/** Name for any code the picker offers ("" for none). */
export function onboardingCountryName(code: string): string {
  if (!code) return '';
  if (code === REMOTE_ONLY) return 'Remote (anywhere)';
  return (
    [...EAST_AFRICA, ...REST_OF_AFRICA].find((c) => c.code === code)?.name ?? countryName(code)
  );
}

/** True for an ISO-2 code the picker offers. */
export function isPickableCountry(code: string): boolean {
  return AFRICAN.has(code) || OTHER_CODES.includes(code);
}

// Countries offered in onboarding before the full list, kept for callers
// that want the short list (site country pages, ui/data/locale_shards.yaml).
export const ONBOARDING_COUNTRIES: { code: string; name: string }[] = [
  { code: 'KE', name: 'Kenya' },
  { code: 'UG', name: 'Uganda' },
  { code: 'TZ', name: 'Tanzania' },
  { code: 'RW', name: 'Rwanda' },
  { code: 'ET', name: 'Ethiopia' },
  { code: 'NG', name: 'Nigeria' },
  { code: 'GH', name: 'Ghana' },
  { code: 'ZA', name: 'South Africa' },
  { code: 'EG', name: 'Egypt' },
  { code: 'MA', name: 'Morocco' },
  { code: 'US', name: 'United States' },
  { code: 'GB', name: 'United Kingdom' },
  { code: 'DE', name: 'Germany' },
  { code: 'IN', name: 'India' },
  { code: 'PH', name: 'Philippines' },
  { code: 'BR', name: 'Brazil' },
];

export const EXPERIENCE_LEVELS = [
  { value: 'entry', label: 'Entry level' },
  { value: 'junior', label: 'Junior (1–2 years)' },
  { value: 'mid', label: 'Mid-level (3–5 years)' },
  { value: 'senior', label: 'Senior (6+ years)' },
  { value: 'lead', label: 'Lead or manager' },
  { value: 'executive', label: 'Executive' },
];
