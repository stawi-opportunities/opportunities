// Relative imports only: the Pages Functions import this file (listingState).
import aliases from '../../../../pkg/locale/country_aliases.json';
import { countryName } from '../utils/countryName';
import { fold } from '../utils/fold';

/** Onboarding's "Remote (anywhere)" choice: no country, preferred_regions ["remote"]. */
export const REMOTE_ONLY = 'REMOTE';

/**
 * Every ISO 3166-1 alpha-2 country and territory where people live and work,
 * the same set the API knows (regionByCountry, pkg/locale/regions.go);
 * ui/e2e/unit/country-list keeps the two equal.
 */
const COUNTRY_CODES: ReadonlySet<string> = new Set(
  (
    'AD AE AF AG AI AL AM AO AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT ' +
    'BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ' +
    'ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GT GU GW GY HK HN HR HT HU ' +
    'ID IE IL IM IN IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT ' +
    'LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI ' +
    'NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE ' +
    'SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA ' +
    'UG US UY UZ VA VC VE VG VI VN VU WF WS XK YE YT ZA ZM ZW'
  ).split(' ')
);

/** Shorter or more familiar than the browser's own names. */
const NAMES: Record<string, string> = {
  CD: 'DR Congo',
  CG: 'Congo (Brazzaville)',
  CI: "Côte d'Ivoire",
  CV: 'Cabo Verde',
  HK: 'Hong Kong',
  MM: 'Myanmar',
  MO: 'Macau',
  PS: 'Palestine',
  TR: 'Turkey',
};

export interface Country {
  code: string;
  name: string;
}

let sorted: Country[] | null = null;

/** Every country, alphabetical by English name. */
export function allCountries(): Country[] {
  sorted ??= [...COUNTRY_CODES]
    .map((code) => ({ code, name: NAMES[code] ?? countryName(code) }))
    .sort((a, b) => a.name.localeCompare(b.name, 'en'));
  return sorted;
}

/** Name for any code the picker offers ("" for none). */
export function onboardingCountryName(code: string): string {
  if (!code) return '';
  if (code === REMOTE_ONLY) return 'Remote (anywhere)';
  return NAMES[code] ?? countryName(code);
}

/** Other names people use ("uk", "holland", "deutschland"), one list with the API. */
const ALIASES: [string, string][] = Object.entries(aliases);

/**
 * Countries for what was typed, likeliest first: the one called exactly that
 * ("uk", "america"), names that start so, its ISO code, other names that
 * start so ("holl"), then names with it inside.
 */
export function searchCountries(typed: string): Country[] {
  const q = fold(typed.replaceAll('.', '')); // "U.K."
  if (!q) return allCountries();
  const rank = (c: Country): number => {
    const name = fold(c.name);
    const also = ALIASES.filter(([, code]) => code === c.code).map(([alias]) => alias);
    if (name === q || also.includes(q)) return 0;
    if (name.startsWith(q)) return 1;
    if (c.code.toLowerCase() === q) return 2;
    if (also.some((a) => a.startsWith(q))) return 3;
    if (` ${name}`.includes(` ${q}`)) return 4;
    return name.includes(q) ? 5 : 9;
  };
  return allCountries()
    .map((c) => ({ c, r: rank(c) }))
    .filter((x) => x.r < 9)
    .sort((a, b) => a.r - b.r)
    .map((x) => x.c);
}

/** True for an ISO-2 code the picker offers. */
export function isPickableCountry(code: string): boolean {
  return COUNTRY_CODES.has(code);
}

export const EXPERIENCE_LEVELS = [
  { value: 'entry', label: 'Entry level' },
  { value: 'junior', label: 'Junior (1–2 years)' },
  { value: 'mid', label: 'Mid-level (3–5 years)' },
  { value: 'senior', label: 'Senior (6+ years)' },
  { value: 'lead', label: 'Lead or manager' },
  { value: 'executive', label: 'Executive' },
];
