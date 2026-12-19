import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

// The product is for job seekers everywhere. This check fails when copy a
// visitor can read (pages, components, page data, chat prompts, message
// templates) presents it as an African product: the word Africa or African
// outside a place name, or a sentence that lists two or more African
// countries and no other country as the places we serve. Place names stay: a
// job in South Africa, a timezone, a region filter's id.

const ROOT = fileURLToPath(new URL('../../../', import.meta.url));

const SCANNED = [
  'ui/content',
  'ui/layouts',
  'ui/data',
  'ui/static/robots.txt',
  'ui/app/src',
  'ui/ats/src',
  'ui/design',
  'functions',
  'definitions/notification-templates',
  'docs/marketing/positioning.md',
  'apps/matching/service/http/v1/me_chat.go',
  'pkg/notify',
  'pkg/placement',
  'pkg/whatsappbot',
];

/** Names of places, peoples and organisations, never positioning. */
const PROPER_NAMES = [
  /\bSouth ?African?s?\b/gi,
  /\bafrika kusini\b/g, // South Africa in Swahili
  /\bCentral African Republic\b/g,
  /\bAfrican[- ]Americans?\b/g,
  /\bAfrican (?:Development Bank|Export-Import Bank|Leadership (?:Academy|University)|Parks|Union)\b/g,
  /\bWest African (?:Examinations Council|Senior School Certificate)\b/g,
  /\b(?:Nation Africa|Africa Check|Africa CDC)\b/g,
  /\bAfrica\/[A-Z][A-Za-z_]+/g, // IANA timezones
];

/** Code, not copy: a region's id ('africa') and variables named after it. */
const IDENTIFIERS = [/(['"])africa\1/g, /\bafrican?(?= :?= |\.has\(|\[)/gi];

/** Facts about places, by file: each a reason this exact text is not positioning. */
const FACTS: Record<string, RegExp[]> = {
  // Region names a seeker may write or a listing may carry, read by the parsers.
  'ui/app/src/onboarding/chatHeuristic.ts': [/'Africa'/g],
  'apps/matching/service/http/v1/me_chat.go': [/"africa": "Africa"/g, /\[\]string\{"Africa"\}/g],
  // Where mobile money and local-currency prices exist.
  'ui/content/terms.md': [/In Kenya, Nigeria, Ghana and Uganda you\s+can pay the price in your local currency/g],
  'ui/data/faq.yaml': [
    /Where mobile money is available \(for example in Kenya, Ghana and Uganda\) you can pay in your local currency/g,
  ],
  'docs/marketing/positioning.md': [/^\| Payment \|.*$/gm, /^## Sources$[\s\S]*/gm],
  // Replaced by lists for every country in the next change (worldwide behaviour).
  'ui/layouts/index.html': [/\$hubs := slice[\s\S]*?-}}/g],
  'ui/app/src/components/onboarding/CountryPicker.tsx': [/label="(?:East|Rest of) Africa"/g],
};

/** A pair of a lookup table (KE: 'Kenya', "ZA" "South Africa"): data, not copy. */
const LOOKUP = /\b[A-Z]{2}["']?:?\s*["'][^"'\n]+["']/g;

/** Any case. An identifier (east_africa, isAfricanCountry) is not a word. */
const AFRICAN = /\b(?:pan-?)?[aá]fri(?:can?s?|kan?|que|caine?s?|can[oa]s?)\b/gi;

/** A city stands for its country, so "Nairobi, Kenya" is one country. */
const CITIES: Record<string, string> = {
  Nairobi: 'Kenya',
  Mombasa: 'Kenya',
  Lagos: 'Nigeria',
  Abuja: 'Nigeria',
  Accra: 'Ghana',
  Kampala: 'Uganda',
  Kigali: 'Rwanda',
  Johannesburg: 'South Africa',
  'Cape Town': 'South Africa',
  'Dar es Salaam': 'Tanzania',
  'Addis Ababa': 'Ethiopia',
  Dakar: 'Senegal',
  Cairo: 'Egypt',
  Casablanca: 'Morocco',
};

const AFRICAN_PLACES = new RegExp(
  `\\b(?:${[
    ...['Algeria', 'Angola', 'Benin', 'Botswana', 'Burkina Faso', 'Burundi', 'Cameroon', 'Cameroun'],
    ...['Cape Verde', 'Cabo Verde', 'Central African Republic', 'Chad', 'Comoros', 'Congo', 'DRC'],
    ...["C[ôo]te d[’']Ivoire", 'Ivory Coast', 'Djibouti', 'Egypt', 'Equatorial Guinea', 'Eritrea', 'Eswatini'],
    ...['Ethiopia', 'Gabon', 'Gambia', 'Ghana', 'Guinea-Bissau', 'Guinea', 'Kenya', 'Lesotho', 'Liberia', 'Libya'],
    ...['Madagascar', 'Malawi', 'Mali', 'Mauritania', 'Mauritius', 'Morocco', 'Mozambique', 'Namibia', 'Nigeria'],
    ...['Niger', 'Rwanda', 'Senegal', 'Seychelles', 'Sierra Leone', 'Somalia', 'South Africa', 'South Sudan'],
    ...['Sudan', 'Swaziland', 'Tanzania', 'Togo', 'Tunisia', 'Uganda', 'Zambia', 'Zimbabwe'],
    ...Object.keys(CITIES),
  ].join('|')})\\b`,
  'g',
);

/** US$ and "US dollars" are a price, not a place we serve. */
const OTHER_COUNTRIES =
  /\b(?:United States|US(?!\$| dollars)|USA|United Kingdom|UK|Germany|India|Brazil|Philippines|Canada|France|Spain|Mexico|Netherlands)\b/;

function files(path: string): string[] {
  const abs = join(ROOT, path);
  if (statSync(abs).isFile()) return [abs];
  return readdirSync(abs, { withFileTypes: true }).flatMap((e) => {
    if (e.name === 'node_modules' || e.name === '__tests__' || e.name === 'testdata') return [];
    return files(join(path, e.name));
  });
}

/** Comments are for developers: only text that can reach a visitor counts. */
export function withoutComments(text: string, file: string): string {
  if (/\.(?:tsx?|go|cjs|mjs)$/.test(file)) {
    return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[\s;{,(])\/\/.*$/gm, '$1');
  }
  if (/\.html$/.test(file)) {
    return text.replace(/\{\{-?\s*\/\*[\s\S]*?\*\/\s*-?\}\}/g, '').replace(/<!--[\s\S]*?-->/g, '');
  }
  if (/\.(?:ya?ml|txt)$/.test(file)) return text.replace(/^\s*#.*$/gm, '');
  return text;
}

/** Every piece of copy in text that presents the product as African. */
export function positioning(text: string, file = ''): string[] {
  let s = withoutComments(text, file).replace(LOOKUP, ' ');
  for (const re of FACTS[file] ?? []) s = s.replace(re, ' ');
  const found: string[] = [];
  for (const sentence of s.split(/(?<=[.!?]["']?)\s+|\n\s*\n|\n(?=\s*[-{<|'"])/)) {
    const named = new Set((sentence.match(AFRICAN_PLACES) ?? []).map((p) => CITIES[p] ?? p));
    if (named.size >= 2 && !OTHER_COUNTRIES.test(sentence)) found.push(sentence.trim());
  }
  for (const re of [...PROPER_NAMES, ...IDENTIFIERS]) s = s.replace(re, ' ');
  for (const line of s.split('\n')) if (line.match(AFRICAN)) found.push(line.trim());
  return found;
}

describe('copy does not present the product as African', () => {
  it('catches positioning and lets place names through', () => {
    for (const copy of [
      'Jobs across Africa, checked every morning.',
      'JOBS ACROSS AFRICA',
      'find work in africa',
      'Jobs across Southern Africa',
      'Scholarships for African students',
      'Des emplois en Afrique',
      'Jobs from Kenya, Nigeria, Ghana and more.',
      'Find work in Kenya and Nigeria.',
      'Employers in Senegal and Cameroon post here.',
      'From US$11 a month in Kenya and Ghana.',
      'In Kenya and Ghana you pay in US dollars.',
    ]) {
      expect(positioning(copy), copy).toHaveLength(1);
    }
    for (const copy of [
      'Jobs in South Africa. Open jobs in Kenya.',
      'A warehouse in Nairobi, Kenya.',
      'Jobs in Kenya, Nigeria, Ghana, India and Germany.',
      'A study of African American history',
      'Analyst at the African Development Bank',
      "const tz = 'Africa/Nairobi';",
      "const region = 'east_africa';",
    ]) {
      expect(positioning(copy), copy).toEqual([]);
    }
  });

  it('holds for every page, component, data file and message template', () => {
    const bad = SCANNED.flatMap(files)
      .filter((f) => /\.(?:md|html|json|ya?ml|tsx?|go|cjs|mjs|txt|webmanifest)$/.test(f))
      .filter((f) => !/(?:\.test\.|\.spec\.|_test\.go$)/.test(f))
      .flatMap((f) => {
        const file = relative(ROOT, f);
        return positioning(readFileSync(f, 'utf8'), file).map((t) => `${file}: ${t.slice(0, 160)}`);
      });
    expect(bad).toEqual([]);
  });
});
