import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';

// The product is for job seekers everywhere. This check fails when copy a
// visitor can read (pages, components, page data, chat prompts, message
// templates) presents it as an African product: the word Africa or African
// outside a place name, or a sentence that lists several African countries
// and no other country as the places we serve. Place names stay: a job in
// South Africa, a timezone, a region filter's id.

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
  'pkg/placement',
  'pkg/whatsappbot',
];

/** Names of places, never positioning. */
const PLACE_NAMES = [
  /\bSouth(?:ern)? ?Africa(?:ns?)?\b/g, // "South Africa", an employer's "SouthernAfrica" URL
  /\bCentral African Republic\b/g,
  /\bWest African Senior School Certificate\b/g,
  /\bAfrica\/[A-Z][A-Za-z_]+/g, // IANA timezones
];

/** Facts about places, by file: each a reason this exact text is not positioning. */
const FACTS: Record<string, RegExp[]> = {
  // Region names a seeker may write or a listing may carry, read by the parsers.
  'ui/app/src/onboarding/chatHeuristic.ts': [/'Africa'/g],
  // What the payment provider can charge, by country.
  'ui/content/terms.md': [/Kenya, Nigeria, Ghana, Uganda and South Africa you are charged/g],
  'ui/data/faq.yaml': [/In Kenya, Ghana and Uganda you pay.*/g],
  // Replaced by lists for every country in the next change (worldwide behaviour).
  'ui/layouts/index.html': [/\$hubs := slice[\s\S]*?-}}/g],
  'ui/app/src/components/onboarding/CountryPicker.tsx': [/label="(?:East|Rest of) Africa"/g],
};

/**
 * Lines in files the pricing change (feat/stawicv-dodo-pricing) also edits.
 * They are reworded right after it merges: delete this map then, and add
 * docs/marketing/positioning.md to SCANNED.
 */
const AFTER_PRICING: Record<string, RegExp[]> = {
  'ui/data/brand.json': [/Jobs across Africa, checked every morning\./g, /job boards across Africa/g],
  'ui/data/faq.yaml': [/is a job board for Africa.*/g],
  'ui/content/about.md': [
    /collects jobs from across Africa/g,
    /Looking for work in Africa/g,
    /for Kenya, Nigeria, Ghana, Uganda,\s+South Africa and more/g,
  ],
  'ui/content/guides/ats-friendly-cv.md': [/Many employers in Africa/g],
  'ui/app/src/i18n/strings.ts': [/'onboard\.africa'.*/g, /opportunities across Africa/g],
};

/** A pair of a lookup table (KE: 'Kenya', "ZA" "South Africa"): data, not copy. */
const LOOKUP = /\b[A-Z]{2}["']?:?\s*["'][^"'\n]+["']/g;

const AFRICAN = /\b(?:[Pp]an-?)?[AÁ]fri(?:can?s?|kan?|que|caine?s?|can[oa]s?)\b/g;

const AFRICAN_COUNTRIES =
  /\b(?:Kenya|Nigeria|Ghana|Uganda|Tanzania|Rwanda|Ethiopia|South Africa|Egypt|Morocco|Zambia|Nairobi|Lagos|Kampala|Accra)\b/g;
const OTHER_COUNTRIES =
  /\b(?:United States|US|USA|United Kingdom|UK|Germany|India|Brazil|Philippines|Canada|France|Spain|Mexico|Netherlands)\b/;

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
  for (const re of [...(AFTER_PRICING[file] ?? []), ...(FACTS[file] ?? [])]) s = s.replace(re, ' ');
  const found: string[] = [];
  for (const sentence of s.split(/(?<=[.!?]["']?)\s+|\n\s*\n|\n(?=\s*[-{<|'"])/)) {
    const named = new Set(sentence.match(AFRICAN_COUNTRIES) ?? []);
    if (named.size >= 3 && !OTHER_COUNTRIES.test(sentence)) found.push(sentence.trim());
  }
  for (const re of PLACE_NAMES) s = s.replace(re, ' ');
  for (const line of s.split('\n')) if (line.match(AFRICAN)) found.push(line.trim());
  return found;
}

describe('copy does not present the product as African', () => {
  it('catches positioning and lets place names through', () => {
    expect(positioning('Jobs across Africa, checked every morning.')).toHaveLength(1);
    expect(positioning('Scholarships for African students')).toHaveLength(1);
    expect(positioning('Des emplois en Afrique')).toHaveLength(1);
    expect(positioning('Jobs from Kenya, Nigeria, Ghana and more.')).toHaveLength(1);
    expect(positioning('Jobs in South Africa. Open jobs in Kenya.')).toEqual([]);
    expect(positioning('Jobs in Kenya, Nigeria, Ghana, India and Germany.')).toEqual([]);
    expect(positioning("const tz = 'Africa/Nairobi';")).toEqual([]);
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
